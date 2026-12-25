package caddy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dockpilot/internal/runtime"
	"dockpilot/internal/store"
)

func TestCaddySyncAndAccessLog5xxParsing(t *testing.T) {
	dir := t.TempDir()
	caddyDir := filepath.Join(dir, "caddy")
	sitesDir := filepath.Join(caddyDir, "sites")
	logsDir := filepath.Join(caddyDir, "logs")

	rt := runtime.NewMockRuntime()
	m := NewManager(caddyDir, sitesDir, logsDir, "dockpilot-caddy", rt)
	if err := m.Init(); err != nil {
		t.Fatalf("Init: %v", err)
	}

	app := &store.App{
		Name:         "payments",
		Mode:         store.ModeCompose,
		ServiceName:  "api",
		InternalPort: 9000,
		Domain:       "payments.api.example.com",
		HealthPath:   "/healthz",
	}
	if err := m.SyncSite(context.Background(), app); err != nil {
		t.Fatalf("SyncSite: %v", err)
	}

	siteBytes, err := os.ReadFile(filepath.Join(sitesDir, "payments.api.example.com.caddy"))
	if err != nil {
		t.Fatalf("read site file: %v", err)
	}
	if !strings.Contains(string(siteBytes), "reverse_proxy api:9000") || !strings.Contains(string(siteBytes), "payments.api.example.com") {
		t.Fatalf("unexpected caddy site content:\n%s", string(siteBytes))
	}

	// Write sample Caddy JSON access log entries (one 200, one 502, one slow 200)
	sampleLog := strings.Join([]string{
		`{"ts":1735100000,"status":200,"duration":0.015,"request":{"host":"payments.api.example.com","method":"GET","uri":"/healthz"}}`,
		`{"ts":1735100005,"status":502,"duration":0.042,"request":{"host":"payments.api.example.com","method":"POST","uri":"/v1/charge"}}`,
		`{"ts":1735100010,"status":200,"duration":2.85,"request":{"host":"payments.api.example.com","method":"GET","uri":"/v1/report"}}`,
		`{"ts":1735100012,"status":500,"duration":0.11,"request":{"host":"other.api.example.com","method":"GET","uri":"/"}}`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(logsDir, "access.log"), []byte(sampleLog), 0o644); err != nil {
		t.Fatalf("write access log: %v", err)
	}

	errs := m.ReadRecentErrors("payments.api.example.com", 10)
	if len(errs) != 2 {
		t.Fatalf("expected 2 errors (502 + slow 200), got %+v", errs)
	}
	if errs[0].Status != 502 || errs[1].DurationMs < 2000 {
		t.Fatalf("unexpected parsed errors: %+v", errs)
	}
}
