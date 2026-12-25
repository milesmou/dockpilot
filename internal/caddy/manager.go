package caddy

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
	return fmt.Sprintf(`# Managed by DockPilot (app=%s)
%s {
	encode zstd gzip
	reverse_proxy %s:%d {
		health_uri %s
		health_interval 15s
		health_timeout 3s
	}
	log {
		output file /var/log/caddy/access.log {
			roll_size 20mb
			roll_keep 5
		}
		format json
	}
}
`, app.Name, app.Domain, upstream, app.InternalPort, safeHealthPath(app.HealthPath))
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

// RenderManagedSite generates a full Caddy v2 site block for proxy, static, or redirect sites.
func (m *Manager) RenderManagedSite(site *store.Site) string {
	domains := site.AllDomains()
	if len(domains) == 0 {
		return ""
	}
	addrs := make([]string, 0, len(domains))
	for _, d := range domains {
		if site.AutoHTTPS {
			addrs = append(addrs, d)
		} else {
			addrs = append(addrs, "http://"+d)
		}
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("# Managed by DockPilot (site=%s type=%s)\n", site.Name, site.Type))
	b.WriteString(strings.Join(addrs, ", "))
	b.WriteString(" {\n")

	if site.EnableGzip && site.Type != store.SiteTypeRedirect {
		b.WriteString("\tencode zstd gzip\n")
	}
	if site.MaxBodyMB > 0 && site.Type != store.SiteTypeRedirect {
		b.WriteString(fmt.Sprintf("\trequest_body {\n\t\tmax_size %dMB\n\t}\n", site.MaxBodyMB))
	}
	if site.BasicAuthUser != "" && site.BasicAuthHash != "" && site.Type != store.SiteTypeRedirect {
		b.WriteString(fmt.Sprintf("\tbasic_auth {\n\t\t%s %s\n\t}\n", site.BasicAuthUser, site.BasicAuthHash))
	}
	if site.CORSEnabled && site.Type != store.SiteTypeRedirect {
		b.WriteString("\t@cors_preflight method OPTIONS\n")
		b.WriteString("\thandle @cors_preflight {\n")
		b.WriteString("\t\theader Access-Control-Allow-Origin \"*\"\n")
		b.WriteString("\t\theader Access-Control-Allow-Methods \"GET, POST, PUT, PATCH, DELETE, OPTIONS\"\n")
		b.WriteString("\t\theader Access-Control-Allow-Headers \"Authorization, Content-Type, X-Requested-With, X-API-Key\"\n")
		b.WriteString("\t\trespond \"\" 204\n")
		b.WriteString("\t}\n")
		b.WriteString("\theader Access-Control-Allow-Origin \"*\"\n")
	}
	if len(site.CustomHeaders) > 0 {
		keys := make([]string, 0, len(site.CustomHeaders))
		for k := range site.CustomHeaders {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			b.WriteString(fmt.Sprintf("\theader %s %q\n", k, site.CustomHeaders[k]))
		}
	}

	switch site.Type {
	case store.SiteTypeStatic:
		rootName := site.RootDir
		if rootName == "" {
			rootName = site.Name
		}
		b.WriteString(fmt.Sprintf("\troot * /srv/www/%s\n", strings.Trim(rootName, "/")))
		if site.SPAFallback {
			b.WriteString("\ttry_files {path} /index.html\n")
		}
		b.WriteString("\tfile_server\n")

	case store.SiteTypeRedirect:
		code := "permanent"
		if site.RedirectCode == 302 {
			code = "temporary"
		}
		target := strings.TrimRight(strings.TrimSpace(site.RedirectURL), "/")
		b.WriteString(fmt.Sprintf("\tredir %s{uri} %s\n", target, code))

	default: // proxy
		if site.HealthPath != "" {
			b.WriteString(fmt.Sprintf("\treverse_proxy %s {\n\t\thealth_uri %s\n\t\thealth_interval 15s\n\t\thealth_timeout 3s\n\t}\n", site.Upstream, safeHealthPath(site.HealthPath)))
		} else {
			b.WriteString(fmt.Sprintf("\treverse_proxy %s\n", site.Upstream))
		}
	}

	if extra := strings.TrimSpace(site.ExtraCaddy); extra != "" {
		for _, line := range strings.Split(extra, "\n") {
			b.WriteString("\t" + line + "\n")
		}
	}

	b.WriteString("\tlog {\n\t\toutput file /var/log/caddy/access.log {\n\t\t\troll_size 20mb\n\t\t\troll_keep 5\n\t\t}\n\t\tformat json\n\t}\n")
	b.WriteString("}\n")
	return b.String()
}

// SyncManagedSite writes/removes a managed site's .caddy file, validates Caddy, and reloads zero-downtime.
func (m *Manager) SyncManagedSite(ctx context.Context, site *store.Site) error {
	if err := m.Init(); err != nil {
		return err
	}
	sitePath := filepath.Join(m.sitesDir, site.Name+".caddy")
	prevBytes, prevErr := os.ReadFile(sitePath)
	hadPrev := prevErr == nil

	if !site.Enabled || strings.TrimSpace(site.Domain) == "" {
		_ = os.Remove(sitePath)
		if err := m.validateAndReload(ctx); err != nil {
			if hadPrev {
				_ = os.WriteFile(sitePath, prevBytes, 0o644)
			}
			return err
		}
		return nil
	}

	content := m.RenderManagedSite(site)
	tmpPath := sitePath + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(content), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, sitePath); err != nil {
		return err
	}

	if err := m.validateAndReload(ctx); err != nil {
		if hadPrev {
			_ = os.WriteFile(sitePath, prevBytes, 0o644)
		} else {
			_ = os.Remove(sitePath)
		}
		return err
	}
	return nil
}

// SyncSite writes the per-app .caddy file, validates Caddy config, and reloads zero-downtime.
// If validation fails, the previous site file is restored automatically.
func (m *Manager) SyncSite(ctx context.Context, app *store.App) error {
	if err := m.Init(); err != nil {
		return err
	}
	sitePath := filepath.Join(m.sitesDir, app.Name+".caddy")
	prevBytes, prevErr := os.ReadFile(sitePath)
	hadPrev := prevErr == nil

	if strings.TrimSpace(app.Domain) == "" {
		_ = os.Remove(sitePath)
		return m.validateAndReload(ctx)
	}

	content := m.RenderSiteConfig(app)
	tmpPath := sitePath + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(content), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, sitePath); err != nil {
		return err
	}

	if err := m.validateAndReload(ctx); err != nil {
		// Roll back site file on failure
		if hadPrev {
			_ = os.WriteFile(sitePath, prevBytes, 0o644)
		} else {
			_ = os.Remove(sitePath)
		}
		return err
	}
	return nil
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
