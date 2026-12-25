package service_test

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dockpilot/internal/service"
	"dockpilot/internal/store"
)

func buildTestZip(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		fw, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := fw.Write([]byte(content)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestWebsiteManagementLifecycle(t *testing.T) {
	orch, _, cfg, _ := setupTestEnv(t)
	ctx := context.Background()
	agent := service.Actor{Type: "agent", ID: "mcp-agent"}
	admin := service.Actor{Type: "admin", ID: "admin"}

	// 1. Creating an App automatically creates its linked proxy Site
	_, err := orch.CreateApp(ctx, agent, service.CreateAppInput{
		Name:         "catalog",
		Mode:         store.ModeImage,
		Image:        "ghcr.io/demo/catalog:v1",
		InternalPort: 8080,
	})
	if err != nil {
		t.Fatalf("create app: %v", err)
	}
	linkedSite, err := orch.GetSiteDetail(ctx, "catalog")
	if err != nil || linkedSite.Site.Type != store.SiteTypeProxy || linkedSite.Site.AppName != "catalog" {
		t.Fatalf("expected auto-linked proxy site for catalog app, got %+v err=%v", linkedSite, err)
	}

	// 2. Create a second proxy site pointing to the same app with aliases, CORS & BasicAuth
	proxyRes, err := orch.CreateSite(ctx, agent, service.CreateSiteInput{
		Name:          "catalog-public",
		Type:          store.SiteTypeProxy,
		AppName:       "catalog",
		Domain:        "shop.api.test.local",
		Aliases:       []string{"www.shop.api.test.local"},
		CORSEnabled:   true,
		MaxBodyMB:     20,
		BasicAuthUser: "ops",
		BasicAuthPass: "s3cret!",
		CustomHeaders: map[string]string{"X-Frame-Options": "DENY"},
	})
	if err != nil {
		t.Fatalf("create proxy site: %v", err)
	}
	if proxyRes.Site.BasicAuthHash != "***" {
		t.Fatalf("expected BasicAuthHash masked, got %q", proxyRes.Site.BasicAuthHash)
	}
	if !strings.Contains(proxyRes.CaddyConf, "shop.api.test.local") ||
		!strings.Contains(proxyRes.CaddyConf, "reverse_proxy catalog:8080") ||
		!strings.Contains(proxyRes.CaddyConf, "max_size 20MB") ||
		!strings.Contains(proxyRes.CaddyConf, "basic_auth") {
		t.Fatalf("unexpected Caddyfile:\n%s", proxyRes.CaddyConf)
	}
	// Alias domain file should also exist on disk
	if _, err := os.Stat(filepath.Join(cfg.CaddySitesDir(), "www.shop.api.test.local.caddy")); err != nil {
		t.Fatalf("expected alias domain caddy file: %v", err)
	}

	// Duplicate domain + same path_prefix "/" must be rejected
	if _, err := orch.CreateSite(ctx, agent, service.CreateSiteInput{
		Name:        "dup-site",
		Type:        store.SiteTypeRedirect,
		Domain:      "www.shop.api.test.local",
		RedirectURL: "https://example.com",
	}); err == nil {
		t.Fatalf("expected domain+path conflict error")
	}

	// Same domain with DIFFERENT path_prefix MUST succeed and merge into ONE host Caddyfile!
	subAPI, err := orch.CreateSite(ctx, agent, service.CreateSiteInput{
		Name:        "shop-orders-v2",
		Type:        store.SiteTypeProxy,
		AppName:     "catalog",
		Domain:      "shop.api.test.local",
		PathPrefix:  "/api/v2/orders",
		StripPrefix: true,
		CORSEnabled: true,
	})
	if err != nil {
		t.Fatalf("expected shared domain with distinct path_prefix to succeed: %v", err)
	}
	subDocs, err := orch.CreateSite(ctx, agent, service.CreateSiteInput{
		Name:        "shop-docs",
		Type:        store.SiteTypeStatic,
		Domain:      "shop.api.test.local",
		PathPrefix:  "/docs",
		StripPrefix: true,
	})
	if err != nil {
		t.Fatalf("expected shared domain /docs static site to succeed: %v", err)
	}
	// Verify longest prefix (/api/v2/orders) precedes /docs which precedes root handle {}
	mergedBytes, err := os.ReadFile(filepath.Join(cfg.CaddySitesDir(), "shop.api.test.local.caddy"))
	if err != nil {
		t.Fatalf("read merged host caddyfile: %v", err)
	}
	merged := string(mergedBytes)
	idxOrders := strings.Index(merged, "path /api/v2/orders /api/v2/orders/*")
	idxDocs := strings.Index(merged, "path /docs /docs/*")
	idxRoot := strings.Index(merged, "\thandle {\n")
	if idxOrders < 0 || idxDocs < 0 || idxRoot < 0 || !(idxOrders < idxDocs && idxDocs < idxRoot) {
		t.Fatalf("expected longest-prefix ordering (/api/v2/orders -> /docs -> root), got:\n%s", merged)
	}
	if !strings.Contains(merged, "uri strip_prefix /api/v2/orders") || !strings.Contains(subDocs.CaddyConf, "uri strip_prefix /docs") {
		t.Fatalf("expected strip_prefix directives in merged Caddyfile:\n%s", merged)
	}
	_ = subAPI

	// 3. Create static site & upload a ZIP archive (with top-level dist/ stripped automatically)
	staticRes, err := orch.CreateSite(ctx, agent, service.CreateSiteInput{
		Name: "docs",
		Type: store.SiteTypeStatic,
	})
	if err != nil {
		t.Fatalf("create static site: %v", err)
	}
	if staticRes.Site.Domain != "docs.api.test.local" || !strings.Contains(staticRes.CaddyConf, "try_files {path} /index.html") {
		t.Fatalf("unexpected static site config: %+v", staticRes)
	}

	zipBytes := buildTestZip(t, map[string]string{
		"dist/index.html":    "<h1>Hello Docs</h1>",
		"dist/assets/app.js": "console.log('ok');",
	})
	nFiles, err := orch.UploadStaticZip(ctx, admin, "docs", zipBytes)
	if err != nil || nFiles != 2 {
		t.Fatalf("upload static zip: count=%d err=%v", nFiles, err)
	}
	deployedIndex, err := os.ReadFile(filepath.Join(cfg.StaticDir(), "docs", "index.html"))
	if err != nil || !strings.Contains(string(deployedIndex), "Hello Docs") {
		t.Fatalf("expected stripped index.html in www/docs, got %q err=%v", string(deployedIndex), err)
	}

	// Zip-Slip path traversal must be blocked
	evilZip := buildTestZip(t, map[string]string{
		"../../evil.txt": "pwned",
	})
	if _, err := orch.UploadStaticZip(ctx, admin, "docs", evilZip); err == nil {
		t.Fatalf("expected zip-slip traversal to be blocked")
	}

	// 4. Create redirect site & toggle disable/enable
	redirRes, err := orch.CreateSite(ctx, agent, service.CreateSiteInput{
		Name:         "old-portal",
		Type:         store.SiteTypeRedirect,
		Domain:       "old.api.test.local",
		RedirectURL:  "https://docs.api.test.local",
		RedirectCode: 301,
	})
	if err != nil || !strings.Contains(redirRes.CaddyConf, "redir https://docs.api.test.local{uri} permanent") {
		t.Fatalf("unexpected redirect site: %+v err=%v", redirRes, err)
	}
	disabled := false
	if _, err := orch.UpdateSite(ctx, agent, "old-portal", service.UpdateSiteInput{Enabled: &disabled}); err != nil {
		t.Fatalf("disable site: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cfg.CaddySitesDir(), "old.api.test.local.caddy")); !os.IsNotExist(err) {
		t.Fatalf("expected disabled site .caddy file to be removed")
	}

	// 5. Agent L2 delete_site -> pending approval -> Admin approves
	ap, deleted, err := orch.RequestDeleteSite(ctx, agent, "docs", "retire docs site")
	if err != nil || deleted || ap == nil || ap.Status != "pending" {
		t.Fatalf("expected L2 approval for agent delete_site, got deleted=%v ap=%+v err=%v", deleted, ap, err)
	}
	decided, err := orch.DecideApproval(ctx, admin, ap.ID, true)
	if err != nil || decided.Status != "executed" {
		t.Fatalf("expected admin approval to delete site, got %+v err=%v", decided, err)
	}
	if _, err := orch.GetSiteDetail(ctx, "docs"); !service.IsNotFound(err) {
		t.Fatalf("expected docs site to be deleted")
	}
}
