package caddy

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"dockpilot/internal/runtime"
	"dockpilot/internal/store"
)

type Manager struct {
	caddyDir      string
	sitesDir      string
	logsDir       string
	containerName string
	rt            runtime.ContainerRuntime
}

type AccessError struct {
	Timestamp  string  `json:"timestamp"`
	Host       string  `json:"host"`
	Method     string  `json:"method"`
	URI        string  `json:"uri"`
	Status     int     `json:"status"`
	DurationMs float64 `json:"duration_ms"`
}

var nonIdentRe = regexp.MustCompile(`[^a-zA-Z0-9_]`)

func NewManager(caddyDir, sitesDir, logsDir, containerName string, rt runtime.ContainerRuntime) *Manager {
	return &Manager{
		caddyDir:      caddyDir,
		sitesDir:      sitesDir,
		logsDir:       logsDir,
		containerName: containerName,
		rt:            rt,
	}
}

func (m *Manager) Init() error {
	for _, dir := range []string{m.caddyDir, m.sitesDir, m.logsDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("mkdir %s: %w", dir, err)
		}
	}
	mainFile := filepath.Join(m.caddyDir, "Caddyfile")
	if _, err := os.Stat(mainFile); os.IsNotExist(err) {
		const master = `{
	log {
		output file /var/log/caddy/access.log {
			roll_size 20mb
			roll_keep 5
		}
		format json
	}
}

import /etc/caddy/sites/*.caddy
`
		if err := os.WriteFile(mainFile, []byte(master), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) RenderSiteConfig(app *store.App) string {
	upstream := app.Name
	if app.Mode == store.ModeCompose && app.ServiceName != "" {
		upstream = app.ServiceName
	}
	site := &store.Site{
		Name:       app.Name,
		Type:       store.SiteTypeProxy,
		Domain:     app.Domain,
		PathPrefix: "/",
		Upstream:   fmt.Sprintf("%s:%d", upstream, app.InternalPort),
		HealthPath: app.HealthPath,
		AutoHTTPS:  true,
		EnableGzip: true,
		Enabled:    true,
	}
	return m.RenderHostBlock(app.Domain, []store.Site{*site})
}

// RenderManagedSite renders the standalone Caddyfile block for a single site (used for dry-run preview).
func (m *Manager) RenderManagedSite(site *store.Site) string {
	domains := site.AllDomains()
	if len(domains) == 0 {
		return ""
	}
	return m.RenderHostBlock(domains[0], []store.Site{*site})
}

// RenderHostBlock renders a merged Caddy v2 block for ONE host serving 1 or more sites distinguished by path_prefix.
// Longest path prefixes are emitted first, and "/" (root) is emitted last as the fallback handle block.
func (m *Manager) RenderHostBlock(host string, sites []store.Site) string {
	if strings.TrimSpace(host) == "" || len(sites) == 0 {
		return ""
	}

	ordered := make([]store.Site, len(sites))
	copy(ordered, sites)
	sort.Slice(ordered, func(i, j int) bool {
		pi := store.NormalizePathPrefix(ordered[i].PathPrefix)
		pj := store.NormalizePathPrefix(ordered[j].PathPrefix)
		// Root "/" always goes last
		if pi == "/" && pj != "/" {
			return false
		}
		if pi != "/" && pj == "/" {
			return true
		}
		if len(pi) != len(pj) {
			return len(pi) > len(pj)
		}
		return ordered[i].Name < ordered[j].Name
	})

	autoHTTPS := false
	names := make([]string, 0, len(ordered))
	for _, s := range ordered {
		if s.AutoHTTPS {
			autoHTTPS = true
		}
		names = append(names, fmt.Sprintf("%s(%s)", s.Name, store.NormalizePathPrefix(s.PathPrefix)))
	}

	addr := host
	if !autoHTTPS {
		addr = "http://" + host
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("# Managed by DockPilot (host=%s routes=%s)\n", host, strings.Join(names, ", ")))
	b.WriteString(addr + " {\n")

	// Fast path: single site on root "/" -> flat clean Caddy block
	if len(ordered) == 1 && store.NormalizePathPrefix(ordered[0].PathPrefix) == "/" {
		writeSiteDirectives(&b, &ordered[0], "\t", false)
	} else {
		// Multi-site shared domain OR non-root path_prefix -> mutually exclusive Caddy handle blocks
		for idx := range ordered {
			s := &ordered[idx]
			prefix := store.NormalizePathPrefix(s.PathPrefix)
			safeID := sanitizeIdent(s.Name)

			if prefix == "/" {
				b.WriteString(fmt.Sprintf("\t# site=%s type=%s path=/\n", s.Name, s.Type))
				b.WriteString("\thandle {\n")
				writeSiteDirectives(&b, s, "\t\t", false)
				b.WriteString("\t}\n")
			} else {
				matcherName := "@site_" + safeID
				b.WriteString(fmt.Sprintf("\t# site=%s type=%s path=%s strip=%t\n", s.Name, s.Type, prefix, s.StripPrefix))
				b.WriteString(fmt.Sprintf("\t%s path %s %s/*\n", matcherName, prefix, prefix))
				b.WriteString(fmt.Sprintf("\thandle %s {\n", matcherName))
				writeSiteDirectives(&b, s, "\t\t", s.StripPrefix)
				b.WriteString("\t}\n")
			}
		}
	}

	b.WriteString("\tlog {\n\t\toutput file /var/log/caddy/access.log {\n\t\t\troll_size 20mb\n\t\t\troll_keep 5\n\t\t}\n\t\tformat json\n\t}\n")
	b.WriteString("}\n")
	return b.String()
}

func writeSiteDirectives(b *strings.Builder, site *store.Site, indent string, stripPrefix bool) {
	prefix := store.NormalizePathPrefix(site.PathPrefix)
	if stripPrefix && prefix != "/" {
		b.WriteString(fmt.Sprintf("%suri strip_prefix %s\n", indent, prefix))
	}

	if site.EnableGzip && site.Type != store.SiteTypeRedirect {
		b.WriteString(indent + "encode zstd gzip\n")
	}
	if site.MaxBodyMB > 0 && site.Type != store.SiteTypeRedirect {
		b.WriteString(fmt.Sprintf("%srequest_body {\n%s\tmax_size %dMB\n%s}\n", indent, indent, site.MaxBodyMB, indent))
	}
	if site.BasicAuthUser != "" && site.BasicAuthHash != "" && site.Type != store.SiteTypeRedirect {
		b.WriteString(fmt.Sprintf("%sbasic_auth {\n%s\t%s %s\n%s}\n", indent, indent, site.BasicAuthUser, site.BasicAuthHash, indent))
	}
	if site.CORSEnabled && site.Type != store.SiteTypeRedirect {
		corsMatcher := "@cors_" + sanitizeIdent(site.Name)
		b.WriteString(fmt.Sprintf("%s%s method OPTIONS\n", indent, corsMatcher))
		b.WriteString(fmt.Sprintf("%shandle %s {\n", indent, corsMatcher))
		b.WriteString(indent + "\theader Access-Control-Allow-Origin \"*\"\n")
		b.WriteString(indent + "\theader Access-Control-Allow-Methods \"GET, POST, PUT, PATCH, DELETE, OPTIONS\"\n")
		b.WriteString(indent + "\theader Access-Control-Allow-Headers \"Authorization, Content-Type, X-Requested-With, X-API-Key\"\n")
		b.WriteString(indent + "\trespond \"\" 204\n")
		b.WriteString(indent + "}\n")
		b.WriteString(indent + "header Access-Control-Allow-Origin \"*\"\n")
	}
	if len(site.CustomHeaders) > 0 {
		keys := make([]string, 0, len(site.CustomHeaders))
		for k := range site.CustomHeaders {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			b.WriteString(fmt.Sprintf("%sheader %s %q\n", indent, k, site.CustomHeaders[k]))
		}
	}

	switch site.Type {
	case store.SiteTypeStatic:
		rootName := site.RootDir
		if rootName == "" {
			rootName = site.Name
		}
		b.WriteString(fmt.Sprintf("%sroot * /srv/www/%s\n", indent, strings.Trim(rootName, "/")))
		if site.SPAFallback {
			b.WriteString(indent + "try_files {path} /index.html\n")
		}
		b.WriteString(indent + "file_server\n")

	case store.SiteTypeRedirect:
		code := "permanent"
		if site.RedirectCode == 302 {
			code = "temporary"
		}
		target := strings.TrimRight(strings.TrimSpace(site.RedirectURL), "/")
		b.WriteString(fmt.Sprintf("%sredir %s{uri} %s\n", indent, target, code))

	default: // proxy
		if site.HealthPath != "" {
			b.WriteString(fmt.Sprintf("%sreverse_proxy %s {\n%s\thealth_uri %s\n%s\thealth_interval 15s\n%s\thealth_timeout 3s\n%s}\n",
				indent, site.Upstream, indent, safeHealthPath(site.HealthPath), indent, indent, indent))
		} else {
			b.WriteString(fmt.Sprintf("%sreverse_proxy %s\n", indent, site.Upstream))
		}
	}

	if extra := strings.TrimSpace(site.ExtraCaddy); extra != "" {
		for _, line := range strings.Split(extra, "\n") {
			b.WriteString(indent + line + "\n")
		}
	}
}

// SyncAllSites groups all enabled sites by host, writes one merged `<host>.caddy` file per host,
// prunes stale .caddy files, validates Caddy config, and reloads zero-downtime.
// If Caddy validation fails, all previous .caddy files are restored atomically.
func (m *Manager) SyncAllSites(ctx context.Context, allSites []store.Site) error {
	if err := m.Init(); err != nil {
		return err
	}

	// Snapshot existing .caddy files for rollback on validation failure
	prevSnapshot := make(map[string][]byte)
	if entries, err := os.ReadDir(m.sitesDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".caddy") {
				if b, err := os.ReadFile(filepath.Join(m.sitesDir, e.Name())); err == nil {
					prevSnapshot[e.Name()] = b
				}
			}
		}
	}

	// Group enabled sites by each bound hostname
	byHost := make(map[string][]store.Site)
	for _, s := range allSites {
		if !s.Enabled {
			continue
		}
		for _, host := range s.AllDomains() {
			h := strings.ToLower(strings.TrimSpace(host))
			if h == "" {
				continue
			}
			byHost[h] = append(byHost[h], s)
		}
	}

	desiredFiles := make(map[string]string, len(byHost))
	for host, group := range byHost {
		filename := host + ".caddy"
		desiredFiles[filename] = m.RenderHostBlock(host, group)
	}

	// Write desired files
	for fname, content := range desiredFiles {
		dst := filepath.Join(m.sitesDir, fname)
		tmp := dst + ".tmp"
		if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
			m.restoreSnapshot(prevSnapshot)
			return err
		}
		if err := os.Rename(tmp, dst); err != nil {
			m.restoreSnapshot(prevSnapshot)
			return err
		}
	}

	// Remove stale .caddy files no longer needed
	for prevName := range prevSnapshot {
		if _, keep := desiredFiles[prevName]; !keep {
			_ = os.Remove(filepath.Join(m.sitesDir, prevName))
		}
	}

	if err := m.validateAndReload(ctx); err != nil {
		m.restoreSnapshot(prevSnapshot)
		return err
	}
	return nil
}

func (m *Manager) restoreSnapshot(snapshot map[string][]byte) {
	if entries, err := os.ReadDir(m.sitesDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".caddy") {
				_ = os.Remove(filepath.Join(m.sitesDir, e.Name()))
			}
		}
	}
	for fname, data := range snapshot {
		_ = os.WriteFile(filepath.Join(m.sitesDir, fname), data, 0o644)
	}
}

// SyncSite writes a single app's .caddy file directly (legacy helper kept for direct tests).
func (m *Manager) SyncSite(ctx context.Context, app *store.App) error {
	if strings.TrimSpace(app.Domain) == "" {
		return nil
	}
	upstream := app.Name
	if app.Mode == store.ModeCompose && app.ServiceName != "" {
		upstream = app.ServiceName
	}
	return m.SyncAllSites(ctx, []store.Site{{
		Name:       app.Name,
		Type:       store.SiteTypeProxy,
		Domain:     app.Domain,
		PathPrefix: "/",
		Upstream:   fmt.Sprintf("%s:%d", upstream, app.InternalPort),
		HealthPath: app.HealthPath,
		AutoHTTPS:  true,
		EnableGzip: true,
		Enabled:    true,
	}})
}

func (m *Manager) RemoveSite(ctx context.Context, appName string) error {
	sitePath := filepath.Join(m.sitesDir, appName+".caddy")
	if _, err := os.Stat(sitePath); os.IsNotExist(err) {
		return nil
	}
	if err := os.Remove(sitePath); err != nil {
		return err
	}
	return m.validateAndReload(ctx)
}

func (m *Manager) validateAndReload(ctx context.Context) error {
	if m.containerName == "" {
		return nil
	}
	if _, err := m.rt.ExecInContainer(ctx, m.containerName, []string{"caddy", "validate", "--config", "/etc/caddy/Caddyfile"}); err != nil {
		return fmt.Errorf("caddy validate failed: %w", err)
	}
	if _, err := m.rt.ExecInContainer(ctx, m.containerName, []string{"caddy", "reload", "--config", "/etc/caddy/Caddyfile"}); err != nil {
		return fmt.Errorf("caddy reload failed: %w", err)
	}
	return nil
}

// ReadRecentErrors parses Caddy's JSON access log for recent 5xx or slow (>2s) requests for a domain.
func (m *Manager) ReadRecentErrors(domain string, limit int) []AccessError {
	if limit <= 0 {
		limit = 10
	}
	logPath := filepath.Join(m.logsDir, "access.log")
	f, err := os.Open(logPath)
	if err != nil {
		return nil
	}
	defer f.Close()

	var matched []AccessError
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var entry struct {
			TS       float64 `json:"ts"`
			Status   int     `json:"status"`
			Duration float64 `json:"duration"`
			Request  struct {
				Host   string `json:"host"`
				Method string `json:"method"`
				URI    string `json:"uri"`
			} `json:"request"`
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}
		if domain != "" && !strings.EqualFold(entry.Request.Host, domain) {
			continue
		}
		if entry.Status >= 500 || entry.Duration > 2.0 {
			ts := time.Unix(int64(entry.TS), 0).UTC().Format(time.RFC3339)
			matched = append(matched, AccessError{
				Timestamp:  ts,
				Host:       entry.Request.Host,
				Method:     entry.Request.Method,
				URI:        entry.Request.URI,
				Status:     entry.Status,
				DurationMs: entry.Duration * 1000,
			})
		}
	}
	if len(matched) > limit {
		matched = matched[len(matched)-limit:]
	}
	return matched
}

func safeHealthPath(p string) string {
	if p == "" {
		return "/health"
	}
	if !strings.HasPrefix(p, "/") {
		return "/" + p
	}
	return p
}

func sanitizeIdent(s string) string {
	out := nonIdentRe.ReplaceAllString(s, "_")
	if out == "" {
		return "site"
	}
	return out
}
