package service

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"dockpilot/internal/caddy"
	"dockpilot/internal/store"
)

var (
	headerNameRe = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
	upstreamRe   = regexp.MustCompile(`^[a-zA-Z0-9._:/-]+$`)
	pathPrefixRe = regexp.MustCompile(`^/([a-zA-Z0-9._~/-]*[a-zA-Z0-9._~-])?$`)
)

type CreateSiteInput struct {
	Name          string            `json:"name"`
	Description   string            `json:"description"`
	Type          store.SiteType    `json:"type"` // proxy | static | redirect
	Domain        string            `json:"domain"`
	Aliases       []string          `json:"aliases,omitempty"`
	PathPrefix    string            `json:"path_prefix,omitempty"`  // default "/"
	StripPrefix   bool              `json:"strip_prefix,omitempty"` // strip path_prefix before proxying/serving
	AppName       string            `json:"app_name,omitempty"`
	Upstream      string            `json:"upstream,omitempty"`
	HealthPath    string            `json:"health_path,omitempty"`
	RedirectURL   string            `json:"redirect_url,omitempty"`
	RedirectCode  int               `json:"redirect_code,omitempty"`
	AutoHTTPS     *bool             `json:"auto_https,omitempty"`
	EnableGzip    *bool             `json:"enable_gzip,omitempty"`
	SPAFallback   *bool             `json:"spa_fallback,omitempty"`
	CORSEnabled   bool              `json:"cors_enabled"`
	MaxBodyMB     int               `json:"max_body_mb"`
	BasicAuthUser string            `json:"basic_auth_user,omitempty"`
	BasicAuthPass string            `json:"basic_auth_pass,omitempty"`
	CustomHeaders map[string]string `json:"custom_headers,omitempty"`
	ExtraCaddy    string            `json:"extra_caddy,omitempty"`
	Enabled       *bool             `json:"enabled,omitempty"`
	DryRun        bool              `json:"dry_run"`
}

type UpdateSiteInput struct {
	Description   *string           `json:"description,omitempty"`
	Type          *store.SiteType   `json:"type,omitempty"`
	Domain        *string           `json:"domain,omitempty"`
	Aliases       *[]string         `json:"aliases,omitempty"`
	PathPrefix    *string           `json:"path_prefix,omitempty"`
	StripPrefix   *bool             `json:"strip_prefix,omitempty"`
	AppName       *string           `json:"app_name,omitempty"`
	Upstream      *string           `json:"upstream,omitempty"`
	HealthPath    *string           `json:"health_path,omitempty"`
	RedirectURL   *string           `json:"redirect_url,omitempty"`
	RedirectCode  *int              `json:"redirect_code,omitempty"`
	AutoHTTPS     *bool             `json:"auto_https,omitempty"`
	EnableGzip    *bool             `json:"enable_gzip,omitempty"`
	SPAFallback   *bool             `json:"spa_fallback,omitempty"`
	CORSEnabled   *bool             `json:"cors_enabled,omitempty"`
	MaxBodyMB     *int              `json:"max_body_mb,omitempty"`
	BasicAuthUser *string           `json:"basic_auth_user,omitempty"`
	BasicAuthPass *string           `json:"basic_auth_pass,omitempty"`
	ClearAuth     bool              `json:"clear_auth,omitempty"`
	CustomHeaders map[string]string `json:"custom_headers,omitempty"`
	ExtraCaddy    *string           `json:"extra_caddy,omitempty"`
	Enabled       *bool             `json:"enabled,omitempty"`
}

type SiteResult struct {
	DryRun    bool          `json:"dry_run,omitempty"`
	Site      store.Site    `json:"site"`
	CaddyConf string        `json:"caddy_config"`
	TLS       TLSCertStatus `json:"tls,omitempty"`
	Message   string        `json:"message"`
}

type SiteDetail struct {
	Site         store.Site          `json:"site"`
	CaddyConf    string              `json:"caddy_config"`
	TLS          TLSCertStatus       `json:"tls"`
	RecentErrors []caddy.AccessError `json:"recent_errors,omitempty"`
	StaticFiles  []string            `json:"static_files,omitempty"`
}

func (o *Orchestrator) ListSites(ctx context.Context) ([]map[string]any, error) {
	sites, err := o.store.ListSites()
	if err != nil {
		return nil, err
	}
	byHost := groupEnabledByHost(sites)
	out := make([]map[string]any, 0, len(sites))
	for _, s := range sites {
		var tlsSt TLSCertStatus
		if s.Enabled && s.AutoHTTPS && s.Domain != "" {
			tlsSt = CheckTLSCert(ctx, s.Domain, o.rt.Mode())
		}
		hostGroup := byHost[strings.ToLower(s.Domain)]
		rendered := o.caddy.RenderManagedSite(&s)
		if len(hostGroup) > 0 {
			rendered = o.caddy.RenderHostBlock(s.Domain, hostGroup)
		}
		out = append(out, map[string]any{
			"site":                s.MaskedCopy(),
			"tls":                 tlsSt,
			"caddy_config":        rendered,
			"shared_domain_count": len(hostGroup),
		})
	}
	return out, nil
}

func (o *Orchestrator) GetSiteDetail(ctx context.Context, name string) (*SiteDetail, error) {
	site, err := o.store.GetSiteByName(name)
	if err != nil {
		return nil, err
	}
	var tlsSt TLSCertStatus
	if site.Enabled && site.AutoHTTPS && site.Domain != "" {
		tlsSt = CheckTLSCert(ctx, site.Domain, o.rt.Mode())
	}
	var staticFiles []string
	if site.Type == store.SiteTypeStatic {
		staticFiles = o.listStaticFiles(site.RootDir)
	}
	rendered := o.caddy.RenderManagedSite(site)
	if allSites, err := o.store.ListSites(); err == nil {
		if group := groupEnabledByHost(allSites)[strings.ToLower(site.Domain)]; len(group) > 0 {
			rendered = o.caddy.RenderHostBlock(site.Domain, group)
		}
	}
	return &SiteDetail{
		Site:         site.MaskedCopy(),
		CaddyConf:    rendered,
		TLS:          tlsSt,
		RecentErrors: o.caddy.ReadRecentErrors(site.Domain, 15),
		StaticFiles:  staticFiles,
	}, nil
}

func (o *Orchestrator) CreateSite(ctx context.Context, actor Actor, in CreateSiteInput) (*SiteResult, error) {
	start := time.Now()
	in.Name = strings.TrimSpace(strings.ToLower(in.Name))
	if !appNameRe.MatchString(in.Name) {
		return nil, fmt.Errorf("invalid site name %q: must match ^[a-z][a-z0-9-]{1,39}$", in.Name)
	}
	if _, err := o.store.GetSiteByName(in.Name); err == nil {
		return nil, fmt.Errorf("site %q already exists", in.Name)
	}

	if in.Type == "" {
		in.Type = store.SiteTypeProxy
	}
	if in.Type != store.SiteTypeProxy && in.Type != store.SiteTypeStatic && in.Type != store.SiteTypeRedirect {
		return nil, fmt.Errorf("site type must be 'proxy', 'static', or 'redirect'")
	}

	settings := o.notifier.Settings()
	baseDomain := strings.TrimSpace(settings.BaseDomain)
	if baseDomain == "" {
		baseDomain = o.cfg.BaseDomain
	}
	domain := strings.ToLower(strings.TrimSpace(in.Domain))
	if domain == "" && baseDomain != "" {
		domain = in.Name + "." + baseDomain
	}
	if !domainRe.MatchString(domain) {
		return nil, fmt.Errorf("invalid domain %q", domain)
	}

	aliases, err := validateAliases(in.Aliases, domain)
	if err != nil {
		return nil, err
	}
	pathPrefix, err := validatePathPrefix(in.PathPrefix)
	if err != nil {
		return nil, err
	}
	if err := validateHeaders(in.CustomHeaders); err != nil {
		return nil, err
	}

	site := &store.Site{
		ID:            newID("site"),
		Name:          in.Name,
		Description:   strings.TrimSpace(in.Description),
		Type:          in.Type,
		Domain:        domain,
		Aliases:       aliases,
		PathPrefix:    pathPrefix,
		StripPrefix:   in.StripPrefix,
		AppName:       strings.TrimSpace(in.AppName),
		Upstream:      strings.TrimSpace(in.Upstream),
		HealthPath:    strings.TrimSpace(in.HealthPath),
		RootDir:       in.Name,
		RedirectURL:   strings.TrimSpace(in.RedirectURL),
		RedirectCode:  in.RedirectCode,
		AutoHTTPS:     boolPtrOr(in.AutoHTTPS, true),
		EnableGzip:    boolPtrOr(in.EnableGzip, true),
		SPAFallback:   boolPtrOr(in.SPAFallback, true),
		CORSEnabled:   in.CORSEnabled,
		MaxBodyMB:     in.MaxBodyMB,
		BasicAuthUser: strings.TrimSpace(in.BasicAuthUser),
		CustomHeaders: in.CustomHeaders,
		ExtraCaddy:    in.ExtraCaddy,
		Enabled:       boolPtrOr(in.Enabled, true),
	}

	if err := o.resolveAndValidateSiteTarget(site); err != nil {
		return nil, err
	}
	if err := o.checkDomainConflict(site); err != nil {
		return nil, err
	}
	if site.BasicAuthUser != "" && in.BasicAuthPass != "" {
		hash, err := bcrypt.GenerateFromPassword([]byte(in.BasicAuthPass), bcrypt.DefaultCost)
		if err != nil {
			return nil, fmt.Errorf("hash basic_auth password: %w", err)
		}
		site.BasicAuthHash = string(hash)
	}

	caddyPreview := o.caddy.RenderManagedSite(site)
	if in.DryRun {
		o.audit(actor, "create_site", site.Name, "L1", map[string]any{"dry_run": true, "type": site.Type, "domain": site.Domain}, "ok", "dry_run validated", time.Since(start))
		return &SiteResult{
			DryRun:    true,
			Site:      site.MaskedCopy(),
			CaddyConf: caddyPreview,
			Message:   "Dry run validated successfully; no site created.",
		}, nil
	}

	if site.Type == store.SiteTypeStatic {
		if err := o.ensureStaticStarter(site); err != nil {
			return nil, err
		}
	}

	if err := o.store.CreateSite(site); err != nil {
		return nil, fmt.Errorf("persist site: %w", err)
	}

	if err := o.syncAllCaddySites(ctx); err != nil {
		_ = o.store.DeleteSite(site.ID)
		o.audit(actor, "create_site", site.Name, "L1", map[string]any{"domain": site.Domain, "path_prefix": site.PathPrefix}, "error", err.Error(), time.Since(start))
		return nil, fmt.Errorf("sync caddy site failed: %w", err)
	}

	allSites, _ := o.store.ListSites()
	mergedConf := o.caddy.RenderHostBlock(site.Domain, groupEnabledByHost(allSites)[strings.ToLower(site.Domain)])
	if mergedConf == "" {
		mergedConf = caddyPreview
	}

	var tlsSt TLSCertStatus
	if site.Enabled && site.AutoHTTPS {
		tlsSt = CheckTLSCert(ctx, site.Domain, o.rt.Mode())
	}

	o.audit(actor, "create_site", site.Name, "L1", map[string]any{"type": site.Type, "domain": site.Domain, "path_prefix": site.PathPrefix, "app_name": site.AppName}, "ok", "created", time.Since(start))
	return &SiteResult{
		Site:      site.MaskedCopy(),
		CaddyConf: mergedConf,
		TLS:       tlsSt,
		Message:   fmt.Sprintf("Site %s (%s) created on %s%s", site.Name, site.Type, site.Domain, site.PathPrefix),
	}, nil
}

func (o *Orchestrator) UpdateSite(ctx context.Context, actor Actor, name string, in UpdateSiteInput) (*SiteResult, error) {
	start := time.Now()
	site, err := o.store.GetSiteByName(name)
	if err != nil {
		return nil, err
	}
	prev := *site

	if in.Description != nil {
		site.Description = strings.TrimSpace(*in.Description)
	}
	if in.Type != nil {
		site.Type = *in.Type
	}
	if in.Domain != nil {
		d := strings.ToLower(strings.TrimSpace(*in.Domain))
		if !domainRe.MatchString(d) {
			return nil, fmt.Errorf("invalid domain %q", d)
		}
		site.Domain = d
	}
	if in.Aliases != nil {
		al, err := validateAliases(*in.Aliases, site.Domain)
		if err != nil {
			return nil, err
		}
		site.Aliases = al
	}
	if in.PathPrefix != nil {
		pp, err := validatePathPrefix(*in.PathPrefix)
		if err != nil {
			return nil, err
		}
		site.PathPrefix = pp
	}
	if in.StripPrefix != nil {
		site.StripPrefix = *in.StripPrefix
	}
	if in.AppName != nil {
		site.AppName = strings.TrimSpace(*in.AppName)
	}
	if in.Upstream != nil {
		site.Upstream = strings.TrimSpace(*in.Upstream)
	}
	if in.HealthPath != nil {
		site.HealthPath = strings.TrimSpace(*in.HealthPath)
	}
	if in.RedirectURL != nil {
		site.RedirectURL = strings.TrimSpace(*in.RedirectURL)
	}
	if in.RedirectCode != nil {
		site.RedirectCode = *in.RedirectCode
	}
	if in.AutoHTTPS != nil {
		site.AutoHTTPS = *in.AutoHTTPS
	}
	if in.EnableGzip != nil {
		site.EnableGzip = *in.EnableGzip
	}
	if in.SPAFallback != nil {
		site.SPAFallback = *in.SPAFallback
	}
	if in.CORSEnabled != nil {
		site.CORSEnabled = *in.CORSEnabled
	}
	if in.MaxBodyMB != nil {
		site.MaxBodyMB = *in.MaxBodyMB
	}
	if in.ClearAuth {
		site.BasicAuthUser = ""
		site.BasicAuthHash = ""
	} else {
		if in.BasicAuthUser != nil {
			site.BasicAuthUser = strings.TrimSpace(*in.BasicAuthUser)
		}
		if in.BasicAuthPass != nil && *in.BasicAuthPass != "" {
			hash, err := bcrypt.GenerateFromPassword([]byte(*in.BasicAuthPass), bcrypt.DefaultCost)
			if err != nil {
				return nil, fmt.Errorf("hash basic_auth password: %w", err)
			}
			site.BasicAuthHash = string(hash)
		}
	}
	if in.CustomHeaders != nil {
		if err := validateHeaders(in.CustomHeaders); err != nil {
			return nil, err
		}
		site.CustomHeaders = in.CustomHeaders
	}
	if in.ExtraCaddy != nil {
		site.ExtraCaddy = *in.ExtraCaddy
	}
	if in.Enabled != nil {
		site.Enabled = *in.Enabled
	}

	if err := o.resolveAndValidateSiteTarget(site); err != nil {
		return nil, err
	}
	if err := o.checkDomainConflict(site); err != nil {
		return nil, err
	}
	if site.Type == store.SiteTypeStatic {
		if site.RootDir == "" {
			site.RootDir = site.Name
		}
		if err := o.ensureStaticStarter(site); err != nil {
			return nil, err
		}
	}

	if err := o.store.UpdateSite(site); err != nil {
		return nil, err
	}
	if err := o.syncAllCaddySites(ctx); err != nil {
		_ = o.store.UpdateSite(&prev)
		o.audit(actor, "update_site", site.Name, "L1", map[string]any{"domain": site.Domain, "path_prefix": site.PathPrefix}, "error", err.Error(), time.Since(start))
		return nil, fmt.Errorf("sync caddy site failed: %w", err)
	}

	// Keep linked app's primary domain in sync if this is the app's primary site
	if site.AppName != "" && site.Name == site.AppName {
		if app, err := o.store.GetAppByName(site.AppName); err == nil && app.Domain != site.Domain {
			app.Domain = site.Domain
			_ = o.store.UpdateApp(app)
		}
	}

	allSites, _ := o.store.ListSites()
	mergedConf := o.caddy.RenderHostBlock(site.Domain, groupEnabledByHost(allSites)[strings.ToLower(site.Domain)])
	if mergedConf == "" {
		mergedConf = o.caddy.RenderManagedSite(site)
	}

	var tlsSt TLSCertStatus
	if site.Enabled && site.AutoHTTPS {
		tlsSt = CheckTLSCert(ctx, site.Domain, o.rt.Mode())
	}
	o.audit(actor, "update_site", site.Name, "L1", map[string]any{"domain": site.Domain, "path_prefix": site.PathPrefix, "enabled": site.Enabled}, "ok", "updated", time.Since(start))
	return &SiteResult{
		Site:      site.MaskedCopy(),
		CaddyConf: mergedConf,
		TLS:       tlsSt,
		Message:   fmt.Sprintf("Site %s updated and Caddy reloaded", site.Name),
	}, nil
}

// RequestDeleteSite enforces the L2 safety gate: Agents queue human approval + Feishu card; Admins delete immediately.
func (o *Orchestrator) RequestDeleteSite(ctx context.Context, actor Actor, siteName, reason string) (*store.Approval, bool, error) {
	start := time.Now()
	site, err := o.store.GetSiteByName(siteName)
	if err != nil {
		return nil, false, err
	}
	if reason == "" {
		reason = "requested by " + actor.ID
	}

	if actor.Type == "agent" {
		payloadBytes, _ := json.Marshal(map[string]any{"name": site.Name, "domain": site.Domain})
		ap := &store.Approval{
			ID:          newID("apr"),
			Action:      "delete_site",
			TargetApp:   site.Name,
			PayloadJSON: string(payloadBytes),
			Reason:      reason,
			RequestedBy: actor.ID,
			Status:      "pending",
		}
		if err := o.store.CreateApproval(ap); err != nil {
			return nil, false, err
		}
		o.notifier.NotifyApproval(ctx, ap, o.cfg.PublicURL)
		o.audit(actor, "delete_site", site.Name, "L2", map[string]any{"reason": reason, "approval_id": ap.ID}, "pending_approval", "queued for human approval", time.Since(start))
		return ap, false, nil
	}

	if err := o.executeDeleteSite(ctx, site); err != nil {
		o.audit(actor, "delete_site", site.Name, "L2", map[string]any{"reason": reason}, "error", err.Error(), time.Since(start))
		return nil, false, err
	}
	o.audit(actor, "delete_site", site.Name, "L2", map[string]any{"reason": reason}, "ok", "deleted", time.Since(start))
	return nil, true, nil
}

func (o *Orchestrator) executeDeleteSite(ctx context.Context, site *store.Site) error {
	if site.Type == store.SiteTypeStatic && site.RootDir != "" {
		src := filepath.Join(o.cfg.StaticDir(), site.RootDir)
		if _, err := os.Stat(src); err == nil {
			_ = os.MkdirAll(o.cfg.ArchiveDir(), 0o755)
			dst := filepath.Join(o.cfg.ArchiveDir(), fmt.Sprintf("site-%s-%s", site.Name, time.Now().Format("20060102-150405")))
			_ = os.Rename(src, dst)
		}
	}
	if err := o.store.DeleteSite(site.ID); err != nil {
		return err
	}
	return o.syncAllCaddySites(ctx)
}

// UploadStaticZip safely extracts a zip bundle into a static site's document root (with Zip-Slip protection).
func (o *Orchestrator) UploadStaticZip(ctx context.Context, actor Actor, siteName string, zipData []byte) (int, error) {
	start := time.Now()
	site, err := o.store.GetSiteByName(siteName)
	if err != nil {
		return 0, err
	}
	if site.Type != store.SiteTypeStatic {
		return 0, fmt.Errorf("site %q is type %s, not static", site.Name, site.Type)
	}

	zr, err := zip.NewReader(bytes.NewReader(zipData), int64(len(zipData)))
	if err != nil {
		return 0, fmt.Errorf("invalid zip archive: %w", err)
	}

	rootDir := filepath.Join(o.cfg.StaticDir(), site.RootDir)
	stageDir := rootDir + ".staging"
	_ = os.RemoveAll(stageDir)
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return 0, err
	}
	defer os.RemoveAll(stageDir)

	const maxTotalBytes = 100 << 20 // 100MB safety limit
	var totalBytes int64
	fileCount := 0

	// Detect optional single top-level folder (e.g. dist/index.html) and strip prefix automatically.
	stripPrefix := detectSingleRootDir(zr.File)

	for _, f := range zr.File {
		relName := strings.TrimPrefix(filepath.ToSlash(f.Name), stripPrefix)
		relName = strings.TrimLeft(relName, "/")
		if relName == "" || strings.HasPrefix(relName, "__MACOSX/") {
			continue
		}
		destPath := filepath.Join(stageDir, filepath.FromSlash(relName))
		cleanStage := filepath.Clean(stageDir) + string(os.PathSeparator)
		if !strings.HasPrefix(filepath.Clean(destPath), cleanStage) {
			return 0, fmt.Errorf("zip path traversal blocked: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(destPath, 0o755); err != nil {
				return 0, err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
			return 0, err
		}
		rc, err := f.Open()
		if err != nil {
			return 0, err
		}
		outFile, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			_ = rc.Close()
			return 0, err
		}
		n, copyErr := io.Copy(outFile, io.LimitReader(rc, maxTotalBytes-totalBytes+1))
		_ = outFile.Close()
		_ = rc.Close()
		if copyErr != nil {
			return 0, copyErr
		}
		totalBytes += n
		if totalBytes > maxTotalBytes {
			return 0, fmt.Errorf("zip extracted size exceeds 100MB limit")
		}
		fileCount++
	}

	if fileCount == 0 {
		return 0, fmt.Errorf("zip archive contained no files")
	}

	// Swap staged directory into place
	backupDir := rootDir + ".prev"
	_ = os.RemoveAll(backupDir)
	if _, err := os.Stat(rootDir); err == nil {
		if err := os.Rename(rootDir, backupDir); err != nil {
			return 0, err
		}
	}
	if err := os.Rename(stageDir, rootDir); err != nil {
		_ = os.Rename(backupDir, rootDir)
		return 0, err
	}
	_ = os.RemoveAll(backupDir)

	o.audit(actor, "upload_static_zip", site.Name, "L1", map[string]any{"files": fileCount, "bytes": totalBytes}, "ok", fmt.Sprintf("deployed %d static files", fileCount), time.Since(start))
	return fileCount, nil
}

// syncAppPrimarySite keeps an app's auto-linked primary proxy site in sync with the apps table.
func (o *Orchestrator) syncAppPrimarySite(ctx context.Context, app *store.App, pathPrefix string, stripPrefix bool) error {
	if strings.TrimSpace(app.Domain) == "" {
		return nil
	}
	upstreamHost := app.Name
	if app.Mode == store.ModeCompose && app.ServiceName != "" {
		upstreamHost = app.ServiceName
	}
	upstream := fmt.Sprintf("%s:%d", upstreamHost, app.InternalPort)

	existing, err := o.store.GetSiteByName(app.Name)
	if err == nil && existing != nil {
		prev := *existing
		existing.Domain = app.Domain
		existing.AppName = app.Name
		existing.Upstream = upstream
		existing.HealthPath = app.HealthPath
		if pathPrefix != "" {
			existing.PathPrefix = store.NormalizePathPrefix(pathPrefix)
			existing.StripPrefix = stripPrefix
		}
		if err := o.checkDomainConflict(existing); err != nil {
			return err
		}
		if err := o.store.UpdateSite(existing); err != nil {
			return err
		}
		if err := o.syncAllCaddySites(ctx); err != nil {
			_ = o.store.UpdateSite(&prev)
			return err
		}
		return nil
	}

	pp := store.NormalizePathPrefix(pathPrefix)
	site := &store.Site{
		ID:          newID("site"),
		Name:        app.Name,
		Description: "Auto-linked site for Docker app " + app.Name,
		Type:        store.SiteTypeProxy,
		Domain:      app.Domain,
		PathPrefix:  pp,
		StripPrefix: stripPrefix,
		AppName:     app.Name,
		Upstream:    upstream,
		HealthPath:  app.HealthPath,
		AutoHTTPS:   true,
		EnableGzip:  true,
		Enabled:     true,
	}
	if err := o.checkDomainConflict(site); err != nil {
		return err
	}
	if err := o.store.CreateSite(site); err != nil {
		return err
	}
	if err := o.syncAllCaddySites(ctx); err != nil {
		_ = o.store.DeleteSite(site.ID)
		return err
	}
	return nil
}

func (o *Orchestrator) syncAllCaddySites(ctx context.Context) error {
	allSites, err := o.store.ListSites()
	if err != nil {
		return err
	}
	return o.caddy.SyncAllSites(ctx, allSites)
}

func groupEnabledByHost(sites []store.Site) map[string][]store.Site {
	byHost := make(map[string][]store.Site)
	for _, s := range sites {
		if !s.Enabled {
			continue
		}
		for _, h := range s.AllDomains() {
			k := strings.ToLower(strings.TrimSpace(h))
			if k != "" {
				byHost[k] = append(byHost[k], s)
			}
		}
	}
	return byHost
}

func (o *Orchestrator) resolveAndValidateSiteTarget(site *store.Site) error {
	switch site.Type {
	case store.SiteTypeProxy:
		if site.AppName != "" {
			app, err := o.store.GetAppByName(site.AppName)
			if err != nil {
				return fmt.Errorf("linked app %q not found", site.AppName)
			}
			host := app.Name
			if app.Mode == store.ModeCompose && app.ServiceName != "" {
				host = app.ServiceName
			}
			site.Upstream = fmt.Sprintf("%s:%d", host, app.InternalPort)
			if site.HealthPath == "" {
				site.HealthPath = app.HealthPath
			}
		}
		if site.Upstream == "" {
			return fmt.Errorf("proxy site requires either app_name or upstream (e.g. service:8080)")
		}
		if !upstreamRe.MatchString(site.Upstream) {
			return fmt.Errorf("invalid upstream address %q", site.Upstream)
		}
	case store.SiteTypeStatic:
		if site.RootDir == "" {
			site.RootDir = site.Name
		}
	case store.SiteTypeRedirect:
		if !strings.HasPrefix(site.RedirectURL, "http://") && !strings.HasPrefix(site.RedirectURL, "https://") {
			return fmt.Errorf("redirect_url must start with http:// or https://")
		}
		if site.RedirectCode != 301 && site.RedirectCode != 302 {
			site.RedirectCode = 301
		}
	}
	return nil
}

func (o *Orchestrator) checkDomainConflict(candidate *store.Site) error {
	if !candidate.Enabled {
		return nil
	}
	sites, err := o.store.ListSites()
	if err != nil {
		return nil
	}
	candPath := store.NormalizePathPrefix(candidate.PathPrefix)
	wanted := make(map[string]bool)
	for _, d := range candidate.AllDomains() {
		wanted[strings.ToLower(d)+"|"+candPath] = true
	}
	for _, s := range sites {
		if s.ID == candidate.ID || !s.Enabled {
			continue
		}
		sp := store.NormalizePathPrefix(s.PathPrefix)
		for _, d := range s.AllDomains() {
			if wanted[strings.ToLower(d)+"|"+sp] {
				return fmt.Errorf("domain %q with path_prefix %q is already bound to site %q", d, sp, s.Name)
			}
		}
	}
	return nil
}

func validatePathPrefix(raw string) (string, error) {
	p := store.NormalizePathPrefix(raw)
	if strings.Contains(p, "..") || !pathPrefixRe.MatchString(p) {
		return "", fmt.Errorf("invalid path_prefix %q: must start with / and contain only URL path characters", raw)
	}
	return p, nil
}

func (o *Orchestrator) ensureStaticStarter(site *store.Site) error {
	dir := filepath.Join(o.cfg.StaticDir(), site.RootDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	indexPath := filepath.Join(dir, "index.html")
	if _, err := os.Stat(indexPath); os.IsNotExist(err) {
		starter := fmt.Sprintf(`<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>%s</title></head>
<body style="font-family:system-ui;background:#0b101b;color:#e8eef9;display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0">
  <div style="text-align:center">
    <h1>%s</h1>
    <p style="color:#8b9bb4">Static site managed by DockPilot + Caddy Automatic HTTPS. Upload a ZIP bundle to deploy.</p>
  </div>
</body>
</html>
`, site.Domain, site.Name)
		return os.WriteFile(indexPath, []byte(starter), 0o644)
	}
	return nil
}

func (o *Orchestrator) listStaticFiles(rootDir string) []string {
	base := filepath.Join(o.cfg.StaticDir(), rootDir)
	var files []string
	_ = filepath.WalkDir(base, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if rel, err := filepath.Rel(base, path); err == nil {
			files = append(files, filepath.ToSlash(rel))
		}
		if len(files) >= 50 {
			return filepath.SkipAll
		}
		return nil
	})
	return files
}

func validateAliases(aliases []string, primary string) ([]string, error) {
	seen := map[string]bool{strings.ToLower(primary): true}
	out := make([]string, 0, len(aliases))
	for _, a := range aliases {
		a = strings.ToLower(strings.TrimSpace(a))
		if a == "" {
			continue
		}
		if !domainRe.MatchString(a) {
			return nil, fmt.Errorf("invalid alias domain %q", a)
		}
		if !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	return out, nil
}

func validateHeaders(headers map[string]string) error {
	for k, v := range headers {
		if !headerNameRe.MatchString(k) {
			return fmt.Errorf("invalid custom header name %q", k)
		}
		if strings.ContainsAny(v, "\r\n") {
			return fmt.Errorf("invalid custom header value for %q", k)
		}
	}
	return nil
}

func detectSingleRootDir(files []*zip.File) string {
	var root string
	for _, f := range files {
		p := filepath.ToSlash(f.Name)
		if p == "" || strings.HasPrefix(p, "__MACOSX/") {
			continue
		}
		parts := strings.Split(p, "/")
		if len(parts) < 2 {
			return ""
		}
		if root == "" {
			root = parts[0] + "/"
		} else if parts[0]+"/" != root {
			return ""
		}
	}
	return root
}

func boolPtrOr(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}
