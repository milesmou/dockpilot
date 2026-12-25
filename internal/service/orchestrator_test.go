package service_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dockpilot/internal/alert"
	"dockpilot/internal/api"
	"dockpilot/internal/caddy"
	"dockpilot/internal/config"
	"dockpilot/internal/runtime"
	"dockpilot/internal/service"
	"dockpilot/internal/store"
)

func setupTestEnv(t *testing.T) (*service.Orchestrator, *api.Server, *config.Config, *runtime.MockRuntime) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		Addr:           "127.0.0.1:0",
		DataDir:        dir,
		BaseDomain:     "api.test.local",
		DockerNetwork:  "dockpilot_net",
		RuntimeMode:    "mock",
		CaddyContainer: "dockpilot-caddy",
		PublicURL:      "https://panel.api.test.local",
		AdminToken:     "test-admin-token",
		AgentToken:     "test-agent-token",
	}
	st, err := store.Open(cfg.DBPath())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	mockRT := runtime.NewMockRuntime()
	cm := caddy.NewManager(cfg.CaddyDir(), cfg.CaddySitesDir(), cfg.CaddyLogsDir(), cfg.CaddyContainer, mockRT)
	if err := cm.Init(); err != nil {
		t.Fatalf("caddy init: %v", err)
	}
	notifier := alert.NewNotifier(st, store.AlertSettings{
		BaseDomain:      cfg.BaseDomain,
		DiskThreshold:   85,
		MemThreshold:    90,
		TLSWarnDays:     14,
		CooldownMinutes: 10,
	})
	orch := service.NewOrchestrator(cfg, st, mockRT, cm, notifier)
	apiSrv := api.NewServer(cfg, orch)
	return orch, apiSrv, cfg, mockRT
}

func TestImageAndComposeLifecycleWithRollbackAndL2Approval(t *testing.T) {
	orch, _, cfg, mockRT := setupTestEnv(t)
	ctx := context.Background()
	agent := service.Actor{Type: "agent", ID: "claude-agent"}
	admin := service.Actor{Type: "admin", ID: "human-admin"}

	// 1. Create image app with wildcard domain + secret env
	created, err := orch.CreateApp(ctx, agent, service.CreateAppInput{
		Name:         "orders",
		Mode:         store.ModeImage,
		Image:        "ghcr.io/demo/orders:v1.0.0",
		InternalPort: 8080,
		HealthPath:   "/health",
		Env: map[string]string{
			"DB_PASSWORD": "super-secret-db-pass",
			"LOG_LEVEL":   "info",
		},
	})
	if err != nil {
		t.Fatalf("create image app: %v", err)
	}
	if created.App.Domain != "orders.api.test.local" {
		t.Fatalf("expected wildcard domain orders.api.test.local, got %s", created.App.Domain)
	}
	if created.App.Env["DB_PASSWORD"] == "super-secret-db-pass" {
		t.Fatalf("expected agent response to mask DB_PASSWORD, got %s", created.App.Env["DB_PASSWORD"])
	}
	caddySite := filepath.Join(cfg.CaddySitesDir(), "orders.api.test.local.caddy")
	if b, err := os.ReadFile(caddySite); err != nil || !strings.Contains(string(b), "reverse_proxy orders:8080") {
		t.Fatalf("expected caddy site file, err=%v content=%s", err, string(b))
	}

	// 2. Deploy an unhealthy image -> must auto-rollback to v1.0.0
	res, err := orch.DeployApp(ctx, agent, service.DeployAppInput{
		Name:  "orders",
		Image: "ghcr.io/demo/orders:v2-unhealthy",
	})
	if err == nil {
		t.Fatalf("expected deploy of unhealthy image to return error")
	}
	if res == nil || !res.RolledBack || res.App.Image != "ghcr.io/demo/orders:v1.0.0" {
		t.Fatalf("expected auto-rollback to v1.0.0, got %+v", res)
	}

	// 3. Inject secret-containing error log and verify diagnose_app masks it
	mockRT.InjectLog("orders", "ERROR failed to auth with super-secret-db-pass connection refused")
	diag, err := orch.DiagnoseApp(ctx, agent, "orders")
	if err != nil {
		t.Fatalf("diagnose_app: %v", err)
	}
	joinedErrs := strings.Join(diag.ErrorLogLines, "\n")
	if strings.Contains(joinedErrs, "super-secret-db-pass") {
		t.Fatalf("secret leaked in diagnose_app error logs: %s", joinedErrs)
	}
	if !strings.Contains(joinedErrs, "[REDACTED:DB_PASSWORD]") {
		t.Fatalf("expected redacted token in logs: %s", joinedErrs)
	}

	// 4. Create compose app (API + Redis)
	composeYAML := `
services:
  api:
    image: ghcr.io/demo/billing:v1
  redis:
    image: redis:7-alpine
`
	compRes, err := orch.CreateApp(ctx, agent, service.CreateAppInput{
		Name:         "billing",
		Mode:         store.ModeCompose,
		ComposeYAML:  composeYAML,
		ServiceName:  "api",
		InternalPort: 3000,
	})
	if err != nil {
		t.Fatalf("create compose app: %v", err)
	}
	if compRes.App.Status != "running" {
		t.Fatalf("expected compose app running, got %s", compRes.App.Status)
	}

	// 5. Agent attempts L2 delete -> must queue pending approval instead of deleting
	ap, deleted, err := orch.RequestDeleteApp(ctx, agent, "orders", "cleanup test app")
	if err != nil {
		t.Fatalf("request delete: %v", err)
	}
	if deleted || ap == nil || ap.Status != "pending" {
		t.Fatalf("expected pending approval, got deleted=%v ap=%+v", deleted, ap)
	}
	if _, err := orch.Store().GetAppByName("orders"); err != nil {
		t.Fatalf("app should still exist before admin approval")
	}

	// 6. Admin approves L2 delete -> app deleted & caddy file removed
	decided, err := orch.DecideApproval(ctx, admin, ap.ID, true)
	if err != nil || decided.Status != "executed" {
		t.Fatalf("expected executed approval, got %+v err=%v", decided, err)
	}
	if _, err := orch.Store().GetAppByName("orders"); !service.IsNotFound(err) {
		t.Fatalf("expected app orders to be deleted after approval")
	}
	if _, err := os.Stat(caddySite); !os.IsNotExist(err) {
		t.Fatalf("expected orders.caddy to be removed after deletion")
	}
}

func TestMCPEndpointEndToEnd(t *testing.T) {
	_, apiSrv, cfg, _ := setupTestEnv(t)
	ts := httptest.NewServer(apiSrv.Handler())
	defer ts.Close()

	callMCP := func(payload map[string]any) map[string]any {
		t.Helper()
		b, _ := json.Marshal(payload)
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+cfg.AgentToken)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("mcp request failed: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200, got %d", resp.StatusCode)
		}
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode mcp response: %v", err)
		}
		return out
	}

	// initialize
	initResp := callMCP(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"})
	if initResp["error"] != nil {
		t.Fatalf("initialize error: %+v", initResp)
	}

	// tools/list -> expect 24 tools (11 app/host + 5 site + 2 image + 4 cron + 2 backup)
	listResp := callMCP(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	tools := listResp["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 24 {
		t.Fatalf("expected 24 MCP tools, got %d", len(tools))
	}

	// tools/call create_app
	callResp := callMCP(map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "create_app",
			"arguments": map[string]any{
				"name":          "hello-api",
				"mode":          "image",
				"image":         "ghcr.io/demo/hello:v1",
				"internal_port": 8000,
			},
		},
	})
	resObj := callResp["result"].(map[string]any)
	if resObj["isError"].(bool) {
		t.Fatalf("create_app via MCP failed: %+v", resObj)
	}

	// tools/call diagnose_app
	diagResp := callMCP(map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "diagnose_app",
			"arguments": map[string]any{"name": "hello-api"},
		},
	})
	if diagResp["result"].(map[string]any)["isError"].(bool) {
		t.Fatalf("diagnose_app via MCP failed: %+v", diagResp)
	}
}
