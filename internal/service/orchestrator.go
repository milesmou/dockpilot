package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"dockpilot/internal/alert"
	"dockpilot/internal/caddy"
	"dockpilot/internal/config"
	"dockpilot/internal/runtime"
	"dockpilot/internal/store"
)

var (
	appNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,39}$`)
	domainRe  = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)+$`)
)

type Actor struct {
	Type string // admin | agent | system
	ID   string
}

type Orchestrator struct {
	cfg      *config.Config
	store    *store.Store
	rt       runtime.ContainerRuntime
	caddy    *caddy.Manager
	notifier *alert.Notifier
}

func NewOrchestrator(cfg *config.Config, st *store.Store, rt runtime.ContainerRuntime, cm *caddy.Manager, n *alert.Notifier) *Orchestrator {
	return &Orchestrator{
		cfg:      cfg,
		store:    st,
		rt:       rt,
		caddy:    cm,
		notifier: n,
	}
}

func (o *Orchestrator) Runtime() runtime.ContainerRuntime { return o.rt }
func (o *Orchestrator) Store() *store.Store               { return o.store }
func (o *Orchestrator) Notifier() *alert.Notifier         { return o.notifier }

type CreateAppInput struct {
	Name         string            `json:"name"`
	Description  string            `json:"description"`
	Mode         store.DeployMode  `json:"mode"` // image | compose
	Image        string            `json:"image"`
	PullPolicy   store.PullPolicy  `json:"pull_policy"` // if-not-present | never | always
	ComposeYAML  string            `json:"compose_yaml"`
	ServiceName  string            `json:"service_name"`
	InternalPort int               `json:"internal_port"`
	Domain       string            `json:"domain"`
	PathPrefix   string            `json:"path_prefix,omitempty"`
	StripPrefix  bool              `json:"strip_prefix,omitempty"`
	HealthPath   string            `json:"health_path"`
	Env          map[string]string `json:"env"`
	DryRun       bool              `json:"dry_run"`
}

type CreateAppResult struct {
	DryRun     bool                      `json:"dry_run"`
	App        store.App                 `json:"app"`
	CaddyConf  string                    `json:"caddy_config,omitempty"`
	Health     runtime.HealthProbeResult `json:"health,omitempty"`
	Message    string                    `json:"message"`
}

func (o *Orchestrator) CreateApp(ctx context.Context, actor Actor, in CreateAppInput) (*CreateAppResult, error) {
	start := time.Now()
	in.Name = strings.TrimSpace(strings.ToLower(in.Name))
	if !appNameRe.MatchString(in.Name) {
		return nil, fmt.Errorf("invalid app name %q: must match ^[a-z][a-z0-9-]{1,39}$", in.Name)
	}
	if in.Mode == "" {
		if strings.TrimSpace(in.ComposeYAML) != "" {
			in.Mode = store.ModeCompose
		} else {
			in.Mode = store.ModeImage
		}
	}
	if in.Mode != store.ModeImage && in.Mode != store.ModeCompose {
		return nil, fmt.Errorf("mode must be 'image' or 'compose'")
	}
	if in.Mode == store.ModeImage && strings.TrimSpace(in.Image) == "" {
		return nil, fmt.Errorf("image is required when mode=image")
	}
	if in.Mode == store.ModeCompose && strings.TrimSpace(in.ComposeYAML) == "" {
		return nil, fmt.Errorf("compose_yaml is required when mode=compose")
	}
	if in.InternalPort == 0 {
		in.InternalPort = 8000
	}
	if in.InternalPort < 1 || in.InternalPort > 65535 {
		return nil, fmt.Errorf("internal_port must be between 1 and 65535")
	}
	if in.HealthPath == "" {
		in.HealthPath = "/health"
	}
	if !strings.HasPrefix(in.HealthPath, "/") {
		in.HealthPath = "/" + in.HealthPath
	}

	settings := o.notifier.Settings()
	baseDomain := strings.TrimSpace(settings.BaseDomain)
	if baseDomain == "" {
		baseDomain = o.cfg.BaseDomain
	}
	if strings.TrimSpace(in.Domain) == "" && baseDomain != "" {
		in.Domain = in.Name + "." + baseDomain
	}
	if in.Domain != "" && !domainRe.MatchString(in.Domain) {
		return nil, fmt.Errorf("invalid domain %q", in.Domain)
	}
	if in.ServiceName == "" {
		in.ServiceName = in.Name
	}

	if existing, err := o.store.GetAppByName(in.Name); err == nil && existing != nil {
		return nil, fmt.Errorf("app %q already exists", in.Name)
	}

	app := &store.App{
		ID:              newID("app"),
		Name:            in.Name,
		Description:     in.Description,
		Mode:            in.Mode,
		Image:           strings.TrimSpace(in.Image),
		PullPolicy:      store.NormalizePullPolicy(in.PullPolicy),
		ComposeYAML:     in.ComposeYAML,
		ServiceName:     in.ServiceName,
		InternalPort:    in.InternalPort,
		Domain:          strings.ToLower(strings.TrimSpace(in.Domain)),
		HealthPath:      in.HealthPath,
		WebhookToken:    generateWebhookToken(),
		Env:             in.Env,
		Status:          "deploying",
		CurrentRevision: 1,
		PrevRevision:    0,
	}
	if app.Env == nil {
		app.Env = map[string]string{}
	}

	caddyPreview := o.caddy.RenderSiteConfig(app)
	if in.DryRun {
		o.audit(actor, "create_app", app.Name, "L1", map[string]any{"dry_run": true, "mode": app.Mode, "domain": app.Domain}, "ok", "dry_run validated", time.Since(start))
		return &CreateAppResult{
			DryRun:    true,
			App:       app.MaskedCopy(),
			CaddyConf: caddyPreview,
			Message:   "Dry run validated successfully; no resources created.",
		}, nil
	}

	if err := o.store.CreateApp(app); err != nil {
		return nil, fmt.Errorf("persist app: %w", err)
	}
	rev := &store.Revision{
		AppID:       app.ID,
		Version:     1,
		Mode:        app.Mode,
		Image:       app.Image,
		ComposeYAML: app.ComposeYAML,
		Status:      "deploying",
		Message:     "initial create",
		Actor:       actor.ID,
	}
	_ = o.store.CreateRevision(rev)

	if err := o.deployRuntime(ctx, app); err != nil {
		_ = o.store.UpdateRevisionStatus(rev.ID, "failed", err.Error())
		_ = o.store.UpdateAppStatus(app.ID, "error")
		o.audit(actor, "create_app", app.Name, "L1", map[string]any{"mode": app.Mode, "domain": app.Domain}, "error", err.Error(), time.Since(start))
		return nil, fmt.Errorf("deploy container failed: %w", err)
	}

	if err := o.syncAppPrimarySite(ctx, app, in.PathPrefix, in.StripPrefix); err != nil {
		_ = o.store.UpdateRevisionStatus(rev.ID, "failed", err.Error())
		_ = o.store.UpdateAppStatus(app.ID, "error")
		o.audit(actor, "create_app", app.Name, "L1", map[string]any{"domain": app.Domain}, "error", err.Error(), time.Since(start))
		return nil, fmt.Errorf("sync caddy route failed: %w", err)
	}

	health := o.waitForHealth(ctx, app)
	if health.OK {
		app.Status = "running"
		_ = o.store.UpdateRevisionStatus(rev.ID, "active", "deployed and healthy")
	} else {
		app.Status = "unhealthy"
		_ = o.store.UpdateRevisionStatus(rev.ID, "active", "deployed but health probe failed: "+health.Error)
	}
	_ = o.store.UpdateApp(app)

	o.audit(actor, "create_app", app.Name, "L1", map[string]any{"mode": app.Mode, "domain": app.Domain}, "ok", "created status="+app.Status, time.Since(start))
	outApp := *app
	if actor.Type == "agent" {
		outApp = app.MaskedCopy()
	}
	return &CreateAppResult{
		App:       outApp,
		CaddyConf: caddyPreview,
		Health:    health,
		Message:   fmt.Sprintf("App %s created (status=%s, domain=https://%s)", app.Name, app.Status, app.Domain),
	}, nil
}

type DeployAppInput struct {
	Name        string            `json:"name"`
	Image       string            `json:"image,omitempty"`
	PullPolicy  store.PullPolicy  `json:"pull_policy,omitempty"`
	ComposeYAML string            `json:"compose_yaml,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	Message     string            `json:"message,omitempty"`
	DryRun      bool              `json:"dry_run"`
}

type DeployAppResult struct {
	DryRun     bool                      `json:"dry_run"`
	RolledBack bool                      `json:"rolled_back"`
	App        store.App                 `json:"app"`
	Revision   int                       `json:"revision"`
	Health     runtime.HealthProbeResult `json:"health,omitempty"`
	Message    string                    `json:"message"`
}

func (o *Orchestrator) DeployApp(ctx context.Context, actor Actor, in DeployAppInput) (*DeployAppResult, error) {
	start := time.Now()
	app, err := o.store.GetAppByName(in.Name)
	if err != nil {
		return nil, err
	}

	prevImage := app.Image
	prevCompose := app.ComposeYAML
	prevRev := app.CurrentRevision

	nextImage := app.Image
	if strings.TrimSpace(in.Image) != "" {
		nextImage = strings.TrimSpace(in.Image)
	}
	nextCompose := app.ComposeYAML
	if strings.TrimSpace(in.ComposeYAML) != "" {
		nextCompose = in.ComposeYAML
	}

	if in.DryRun {
		preview := app.MaskedCopy()
		preview.Image = nextImage
		preview.ComposeYAML = nextCompose
		return &DeployAppResult{
			DryRun:   true,
			App:      preview,
			Revision: app.CurrentRevision + 1,
			Message:  fmt.Sprintf("Dry run OK: would deploy revision %d", app.CurrentRevision+1),
		}, nil
	}

	nextVersion := app.CurrentRevision + 1
	app.Image = nextImage
	if strings.TrimSpace(string(in.PullPolicy)) != "" {
		app.PullPolicy = store.NormalizePullPolicy(in.PullPolicy)
	}
	app.ComposeYAML = nextCompose
	if len(in.Env) > 0 {
		if app.Env == nil {
			app.Env = map[string]string{}
		}
		for k, v := range in.Env {
			app.Env[k] = v
		}
	}
	app.Status = "deploying"
	_ = o.store.UpdateApp(app)

	msg := in.Message
	if msg == "" {
		msg = "deploy via " + actor.Type
	}
	rev := &store.Revision{
		AppID:       app.ID,
		Version:     nextVersion,
		Mode:        app.Mode,
		Image:       app.Image,
		ComposeYAML: app.ComposeYAML,
		Status:      "deploying",
		Message:     msg,
		Actor:       actor.ID,
	}
	_ = o.store.CreateRevision(rev)

	deployErr := o.deployRuntime(ctx, app)
	var health runtime.HealthProbeResult
	if deployErr == nil {
		health = o.waitForHealth(ctx, app)
	}

	if deployErr != nil || !health.OK {
		failReason := ""
		if deployErr != nil {
			failReason = deployErr.Error()
		} else {
			failReason = "health probe failed: " + health.Error
		}
		_ = o.store.UpdateRevisionStatus(rev.ID, "failed", failReason)

		// Auto-rollback to previous working snapshot if available!
		rolledBack := false
		if prevRev > 0 && (prevImage != "" || prevCompose != "") {
			app.Image = prevImage
			app.ComposeYAML = prevCompose
			if rbErr := o.deployRuntime(ctx, app); rbErr == nil {
				rbHealth := o.waitForHealth(ctx, app)
				if rbHealth.OK {
					app.Status = "running"
					rolledBack = true
				} else {
					app.Status = "unhealthy"
				}
			} else {
				app.Status = "error"
			}
			_ = o.store.UpdateApp(app)
		} else {
			app.Status = "error"
			_ = o.store.UpdateApp(app)
		}

		alertBody := fmt.Sprintf("**应用**：`%s`\n**目标版本**：v%d\n**失败原因**：%s\n**自动回滚**：%v (回退至 v%d)", app.Name, nextVersion, failReason, rolledBack, prevRev)
		o.notifier.Notify(ctx, "deploy-fail:"+app.Name, "warning", "deploy", app.Name, fmt.Sprintf("[发布失败已自动回滚] %s", app.Name), alertBody)
		o.audit(actor, "deploy_app", app.Name, "L1", map[string]any{"version": nextVersion, "rolled_back": rolledBack}, "error", failReason, time.Since(start))

		outApp := *app
		if actor.Type == "agent" {
			outApp = app.MaskedCopy()
		}
		return &DeployAppResult{
			RolledBack: rolledBack,
			App:        outApp,
			Revision:   prevRev,
			Health:     health,
			Message:    fmt.Sprintf("Deploy v%d failed (%s); auto_rollback=%t", nextVersion, failReason, rolledBack),
		}, fmt.Errorf("deploy failed (%s); auto_rollback=%t", failReason, rolledBack)
	}

	app.PrevRevision = prevRev
	app.CurrentRevision = nextVersion
	app.Status = "running"
	_ = o.store.UpdateApp(app)
	_ = o.store.UpdateRevisionStatus(rev.ID, "active", "deployed and healthy")
	_ = o.syncAppPrimarySite(ctx, app, "", false)

	o.audit(actor, "deploy_app", app.Name, "L1", map[string]any{"version": nextVersion}, "ok", "healthy", time.Since(start))
	outApp := *app
	if actor.Type == "agent" {
		outApp = app.MaskedCopy()
	}
	return &DeployAppResult{
		App:      outApp,
		Revision: nextVersion,
		Health:   health,
		Message:  fmt.Sprintf("App %s deployed to revision v%d and passed health check", app.Name, nextVersion),
	}, nil
}

func (o *Orchestrator) RollbackApp(ctx context.Context, actor Actor, appName string, targetVersion int) (*DeployAppResult, error) {
	start := time.Now()
	app, err := o.store.GetAppByName(appName)
	if err != nil {
		return nil, err
	}
	if targetVersion <= 0 {
		targetVersion = app.PrevRevision
	}
	if targetVersion <= 0 {
		return nil, fmt.Errorf("no previous revision available to roll back")
	}
	rev, err := o.store.GetRevision(app.ID, targetVersion)
	if err != nil {
		return nil, fmt.Errorf("revision v%d not found: %w", targetVersion, err)
	}

	app.Mode = rev.Mode
	app.Image = rev.Image
	app.ComposeYAML = rev.ComposeYAML
	if err := o.deployRuntime(ctx, app); err != nil {
		o.audit(actor, "rollback_app", app.Name, "L1", map[string]any{"target_version": targetVersion}, "error", err.Error(), time.Since(start))
		return nil, err
	}
	health := o.waitForHealth(ctx, app)
	app.PrevRevision = app.CurrentRevision
	app.CurrentRevision = targetVersion
	if health.OK {
		app.Status = "running"
	} else {
		app.Status = "unhealthy"
	}
	_ = o.store.UpdateApp(app)
	_ = o.syncAppPrimarySite(ctx, app, "", false)

	o.audit(actor, "rollback_app", app.Name, "L1", map[string]any{"target_version": targetVersion}, "ok", "rolled back", time.Since(start))
	outApp := *app
	if actor.Type == "agent" {
		outApp = app.MaskedCopy()
	}
	return &DeployAppResult{
		RolledBack: true,
		App:        outApp,
		Revision:   targetVersion,
		Health:     health,
		Message:    fmt.Sprintf("Rolled back %s to revision v%d (health_ok=%t)", app.Name, targetVersion, health.OK),
	}, nil
}

func (o *Orchestrator) RestartApp(ctx context.Context, actor Actor, appName string) (runtime.HealthProbeResult, error) {
	start := time.Now()
	app, err := o.store.GetAppByName(appName)
	if err != nil {
		return runtime.HealthProbeResult{}, err
	}
	if err := o.rt.RestartApp(ctx, app, o.appDir(app.Name)); err != nil {
		o.audit(actor, "restart_app", app.Name, "L1", nil, "error", err.Error(), time.Since(start))
		return runtime.HealthProbeResult{}, err
	}
	health := o.waitForHealth(ctx, app)
	if health.OK {
		_ = o.store.UpdateAppStatus(app.ID, "running")
	} else {
		_ = o.store.UpdateAppStatus(app.ID, "unhealthy")
	}
	o.audit(actor, "restart_app", app.Name, "L1", nil, "ok", fmt.Sprintf("health_ok=%t", health.OK), time.Since(start))
	return health, nil
}

func (o *Orchestrator) BindDomain(ctx context.Context, actor Actor, appName, domain string) (*store.App, TLSCertStatus, error) {
	start := time.Now()
	domain = strings.ToLower(strings.TrimSpace(domain))
	if !domainRe.MatchString(domain) {
		return nil, TLSCertStatus{}, fmt.Errorf("invalid domain %q", domain)
	}
	app, err := o.store.GetAppByName(appName)
	if err != nil {
		return nil, TLSCertStatus{}, err
	}
	oldDomain := app.Domain
	app.Domain = domain
	if err := o.syncAppPrimarySite(ctx, app, "", false); err != nil {
		app.Domain = oldDomain
		o.audit(actor, "bind_domain", app.Name, "L1", map[string]any{"domain": domain}, "error", err.Error(), time.Since(start))
		return nil, TLSCertStatus{}, err
	}
	if err := o.store.UpdateApp(app); err != nil {
		return nil, TLSCertStatus{}, err
	}
	tlsStatus := CheckTLSCert(ctx, domain, o.rt.Mode())
	o.audit(actor, "bind_domain", app.Name, "L1", map[string]any{"old_domain": oldDomain, "domain": domain}, "ok", "caddy reloaded", time.Since(start))
	out := *app
	if actor.Type == "agent" {
		out = app.MaskedCopy()
	}
	return &out, tlsStatus, nil
}

// RequestDeleteApp enforces the L2 safety gate:
// - Agents cannot delete immediately; an approval ticket is created and sent to Feishu.
// - Admins execute soft-archive immediately.
func (o *Orchestrator) RequestDeleteApp(ctx context.Context, actor Actor, appName, reason string) (*store.Approval, bool, error) {
	start := time.Now()
	app, err := o.store.GetAppByName(appName)
	if err != nil {
		return nil, false, err
	}
	if reason == "" {
		reason = "requested by " + actor.ID
	}

	if actor.Type == "agent" {
		payloadBytes, _ := json.Marshal(map[string]any{"name": app.Name})
		ap := &store.Approval{
			ID:          newID("apr"),
			Action:      "delete_app",
			TargetApp:   app.Name,
			PayloadJSON: string(payloadBytes),
			Reason:      reason,
			RequestedBy: actor.ID,
			Status:      "pending",
		}
		if err := o.store.CreateApproval(ap); err != nil {
			return nil, false, err
		}
		o.notifier.NotifyApproval(ctx, ap, o.cfg.PublicURL)
		o.audit(actor, "delete_app", app.Name, "L2", map[string]any{"reason": reason, "approval_id": ap.ID}, "pending_approval", "queued for human approval", time.Since(start))
		return ap, false, nil
	}

	if err := o.executeDeleteApp(ctx, app); err != nil {
		o.audit(actor, "delete_app", app.Name, "L2", map[string]any{"reason": reason}, "error", err.Error(), time.Since(start))
		return nil, false, err
	}
	o.audit(actor, "delete_app", app.Name, "L2", map[string]any{"reason": reason}, "ok", "archived and deleted", time.Since(start))
	return nil, true, nil
}

func (o *Orchestrator) DecideApproval(ctx context.Context, actor Actor, approvalID string, approve bool) (*store.Approval, error) {
	start := time.Now()
	if actor.Type != "admin" {
		return nil, fmt.Errorf("only admin can approve or reject L2 actions")
	}
	ap, err := o.store.GetApproval(approvalID)
	if err != nil {
		return nil, err
	}
	if ap.Status != "pending" {
		return nil, fmt.Errorf("approval %s is already %s", ap.ID, ap.Status)
	}
	if !approve {
		if err := o.store.UpdateApprovalDecision(ap.ID, "rejected", actor.ID, "rejected by admin"); err != nil {
			return nil, err
		}
		o.audit(actor, "reject_approval", ap.TargetApp, "L2", map[string]any{"approval_id": ap.ID}, "ok", "rejected", time.Since(start))
		return o.store.GetApproval(ap.ID)
	}

	// Execute approved L2 action
	var execErr error
	switch ap.Action {
	case "delete_app":
		app, err := o.store.GetAppByName(ap.TargetApp)
		if err != nil {
			execErr = err
		} else {
			execErr = o.executeDeleteApp(ctx, app)
		}
	case "delete_site":
		site, err := o.store.GetSiteByName(ap.TargetApp)
		if err != nil {
			execErr = err
		} else {
			execErr = o.executeDeleteSite(ctx, site)
		}
	case "delete_cron_job":
		job, err := o.store.GetCronJobByName(ap.TargetApp)
		if err != nil {
			execErr = err
		} else {
			execErr = o.store.DeleteCronJob(job.ID)
		}
	default:
		execErr = fmt.Errorf("unsupported approval action: %s", ap.Action)
	}

	if execErr != nil {
		_ = o.store.UpdateApprovalDecision(ap.ID, "failed", actor.ID, execErr.Error())
		o.audit(actor, "approve_action", ap.TargetApp, "L2", map[string]any{"approval_id": ap.ID}, "error", execErr.Error(), time.Since(start))
		return o.store.GetApproval(ap.ID)
	}
	_ = o.store.UpdateApprovalDecision(ap.ID, "executed", actor.ID, "approved and executed")
	o.audit(actor, "approve_action", ap.TargetApp, "L2", map[string]any{"approval_id": ap.ID, "action": ap.Action}, "ok", "executed", time.Since(start))
	return o.store.GetApproval(ap.ID)
}

func (o *Orchestrator) executeDeleteApp(ctx context.Context, app *store.App) error {
	_ = o.rt.StopAndRemoveApp(ctx, app, o.appDir(app.Name))
	if linkedSites, err := o.store.ListSitesByAppName(app.Name); err == nil {
		for _, ls := range linkedSites {
			_ = o.executeDeleteSite(ctx, &ls)
		}
	}
	_ = o.caddy.RemoveSite(ctx, app.Name)

	// Archive disk folder instead of hard rm -rf
	src := o.appDir(app.Name)
	if _, err := os.Stat(src); err == nil {
		_ = os.MkdirAll(o.cfg.ArchiveDir(), 0o755)
		dst := filepath.Join(o.cfg.ArchiveDir(), fmt.Sprintf("%s-%s", app.Name, time.Now().Format("20060102-150405")))
		_ = os.Rename(src, dst)
	}
	return o.store.DeleteApp(app.ID)
}

func (o *Orchestrator) GetLogs(ctx context.Context, actor Actor, appName string, tail int, keyword string) (string, error) {
	app, err := o.store.GetAppByName(appName)
	if err != nil {
		return "", err
	}
	if tail <= 0 {
		tail = 100
	}
	if tail > 500 {
		tail = 500
	}
	logs, err := o.rt.GetLogs(ctx, app, tail)
	if err != nil {
		return "", err
	}
	// Always redact secrets for agents (and inline secrets generally)
	logs = store.RedactText(logs, app.Env)
	if kw := strings.TrimSpace(strings.ToLower(keyword)); kw != "" {
		var filtered []string
		for _, line := range strings.Split(logs, "\n") {
			if strings.Contains(strings.ToLower(line), kw) {
				filtered = append(filtered, line)
			}
		}
		logs = strings.Join(filtered, "\n")
	}
	return logs, nil
}

func (o *Orchestrator) GetHostHealth(ctx context.Context) (map[string]any, error) {
	host := CollectHostMetrics(o.cfg.DataDir, o.rt.Mode())
	apps, _ := o.store.ListApps()
	sites, _ := o.store.ListSites()
	seenDomains := make(map[string]bool)
	certs := make([]TLSCertStatus, 0, len(sites)+len(apps))
	for _, s := range sites {
		if !s.Enabled || !s.AutoHTTPS || s.Domain == "" {
			continue
		}
		if !seenDomains[s.Domain] {
			seenDomains[s.Domain] = true
			certs = append(certs, CheckTLSCert(ctx, s.Domain, o.rt.Mode()))
		}
	}
	for _, a := range apps {
		if a.Domain != "" && !seenDomains[a.Domain] {
			seenDomains[a.Domain] = true
			certs = append(certs, CheckTLSCert(ctx, a.Domain, o.rt.Mode()))
		}
	}
	containers, _ := o.rt.ListManagedContainers(ctx)
	return map[string]any{
		"host":             host,
		"app_count":        len(apps),
		"site_count":       len(sites),
		"container_count":  len(containers),
		"tls_certificates": certs,
	}, nil
}

func (o *Orchestrator) deployRuntime(ctx context.Context, app *store.App) error {
	if app.Mode == store.ModeCompose {
		return o.rt.DeployCompose(ctx, app, o.appDir(app.Name))
	}
	return o.rt.DeployImage(ctx, app)
}

func (o *Orchestrator) waitForHealth(ctx context.Context, app *store.App) runtime.HealthProbeResult {
	attempts := 5
	interval := 1500 * time.Millisecond
	if o.rt.Mode() == "mock" {
		attempts = 1
		interval = 10 * time.Millisecond
	}
	var last runtime.HealthProbeResult
	for i := 0; i < attempts; i++ {
		last = o.rt.ProbeHealth(ctx, app)
		if last.OK {
			return last
		}
		if i < attempts-1 {
			select {
			case <-ctx.Done():
				return last
			case <-time.After(interval):
			}
		}
	}
	return last
}

func (o *Orchestrator) appDir(name string) string {
	return filepath.Join(o.cfg.AppsDir(), name)
}

func (o *Orchestrator) audit(actor Actor, action, target, risk string, params map[string]any, status, summary string, dur time.Duration) {
	pJSON := "{}"
	if params != nil {
		if b, err := json.Marshal(params); err == nil {
			pJSON = string(b)
		}
	}
	_ = o.store.AppendAuditLog(&store.AuditLog{
		ActorType:  actor.Type,
		ActorID:    actor.ID,
		Action:     action,
		Target:     target,
		RiskLevel:  risk,
		ParamsJSON: pJSON,
		Status:     status,
		Summary:    summary,
		DurationMs: dur.Milliseconds(),
	})
}

func newID(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}

func IsNotFound(err error) bool {
	return errors.Is(err, store.ErrNotFound)
}
