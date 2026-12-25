package service_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"dockpilot/internal/service"
	"dockpilot/internal/store"
)

func TestWebhookCronAndBackupEndToEnd(t *testing.T) {
	orch, apiSrv, cfg, _ := setupTestEnv(t)
	ctx := context.Background()
	admin := service.Actor{Type: "admin", ID: "admin"}
	agent := service.Actor{Type: "agent", ID: "mcp-agent"}

	ts := httptest.NewServer(apiSrv.Handler())
	defer ts.Close()

	// 1. Create an app & test CI/CD Webhook deploy
	if _, err := orch.CreateApp(ctx, admin, service.CreateAppInput{
		Name:         "orders-ci",
		Mode:         store.ModeImage,
		Image:        "ghcr.io/demo/orders:v1",
		InternalPort: 8080,
	}); err != nil {
		t.Fatalf("create app: %v", err)
	}

	whTok, err := orch.GetOrInitWebhookToken("orders-ci")
	if err != nil || !strings.HasPrefix(whTok, "dp_wh_") {
		t.Fatalf("expected dp_wh_ token, got %q err=%v", whTok, err)
	}

	// Wrong token must be rejected with 401
	badResp, err := http.Post(ts.URL+"/api/webhooks/deploy/orders-ci?token=wrong", "application/json", strings.NewReader(`{"image":"ghcr.io/demo/orders:v2"}`))
	if err != nil || badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong webhook token, got status=%v err=%v", badResp.StatusCode, err)
	}
	_ = badResp.Body.Close()

	// Valid token deploys v2 cleanly
	okResp, err := http.Post(ts.URL+"/api/webhooks/deploy/orders-ci?token="+whTok, "application/json", strings.NewReader(`{"image":"ghcr.io/demo/orders:v2","message":"gh actions #99"}`))
	if err != nil || okResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(okResp.Body)
		t.Fatalf("expected 200 on webhook deploy, got status=%d body=%s err=%v", okResp.StatusCode, string(b), err)
	}
	_ = okResp.Body.Close()

	updatedApp, _ := orch.Store().GetAppByName("orders-ci")
	if updatedApp.Image != "ghcr.io/demo/orders:v2" || updatedApp.CurrentRevision != 2 {
		t.Fatalf("expected app updated to v2, got %+v", updatedApp)
	}

	// 2. Test System Backup + Off-site S3 upload + Rotation (keep_count=2)
	uploadedKeys := make([]string, 0)
	deletedKeys := make([]string, 0)
	fakeS3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPut:
			uploadedKeys = append(uploadedKeys, r.URL.Path)
			w.WriteHeader(http.StatusOK)
		case http.MethodDelete:
			deletedKeys = append(deletedKeys, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer fakeS3.Close()

	if err := orch.SaveBackupConfig(admin, store.BackupConfig{
		S3Endpoint:  fakeS3.URL,
		S3Bucket:    "dp-bak",
		S3Region:    "auto",
		S3AccessKey: "ak",
		S3SecretKey: "sk",
		S3Prefix:    "prod",
		S3PathStyle: true,
		KeepCount:   2,
	}); err != nil {
		t.Fatalf("SaveBackupConfig: %v", err)
	}

	rec1, err := orch.RunBackup(ctx, agent, service.RunBackupInput{
		Name:       "sys-snap",
		TargetType: store.BackupTypeSystem,
	})
	if err != nil || !rec1.RemoteSynced || rec1.SizeBytes == 0 {
		t.Fatalf("RunBackup system failed: rec=%+v err=%v", rec1, err)
	}

	// Verify archive contains hot-copied dockpilot.db & caddy/sites/orders-ci.api.test.local.caddy
	rawArchive, err := os.ReadFile(rec1.LocalPath)
	if err != nil {
		t.Fatalf("read backup archive: %v", err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(rawArchive))
	if err != nil {
		t.Fatalf("gzip open: %v", err)
	}
	tr := tar.NewReader(gz)
	foundDB, foundCaddy := false, false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar next: %v", err)
		}
		if hdr.Name == "dockpilot.db" {
			foundDB = true
		}
		if strings.HasSuffix(hdr.Name, "orders-ci.api.test.local.caddy") {
			foundCaddy = true
		}
	}
	_ = gz.Close()
	if !foundDB || !foundCaddy {
		t.Fatalf("system backup missing expected files: foundDB=%v foundCaddy=%v", foundDB, foundCaddy)
	}

	// Run 2 more backups -> retention keep_count=2 should prune oldest locally and remotely
	_, _ = orch.RunBackup(ctx, agent, service.RunBackupInput{Name: "sys-2", TargetType: store.BackupTypeSystem})
	_, _ = orch.RunBackup(ctx, agent, service.RunBackupInput{Name: "sys-3", TargetType: store.BackupTypeSystem})
	allBaks, _ := orch.ListBackups(20)
	if len(allBaks) != 2 {
		t.Fatalf("expected retention keep_count=2, got %d backups", len(allBaks))
	}
	if len(uploadedKeys) != 3 || len(deletedKeys) != 1 {
		t.Fatalf("expected 3 S3 uploads and 1 pruned delete, got uploads=%d deletes=%d", len(uploadedKeys), len(deletedKeys))
	}

	// 3. Test Cron Jobs: HTTP job + Backup job + Agent L2 delete gate
	pingHit := false
	pingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pingHit = true
		_, _ = w.Write([]byte("pong"))
	}))
	defer pingSrv.Close()

	job, err := orch.CreateCronJob(agent, service.CreateCronJobInput{
		Name:     "ping-job",
		Schedule: "@hourly",
		Type:     store.CronTypeHTTP,
		Payload:  map[string]any{"method": "GET", "url": pingSrv.URL},
	})
	if err != nil || job.NextRunAt == nil {
		t.Fatalf("CreateCronJob: job=%+v err=%v", job, err)
	}
	run, err := orch.RunCronJobNow(ctx, agent, "ping-job")
	if err != nil || run.Status != "ok" || !pingHit {
		t.Fatalf("RunCronJobNow failed: run=%+v hit=%v err=%v", run, pingHit, err)
	}

	// Agent L2 delete_cron_job -> pending approval -> Admin approves
	ap, deleted, err := orch.RequestDeleteCronJob(ctx, agent, "ping-job", "cleanup test")
	if err != nil || deleted || ap == nil || ap.Status != "pending" {
		t.Fatalf("expected L2 approval for agent delete_cron_job, got deleted=%v ap=%+v err=%v", deleted, ap, err)
	}
	decided, err := orch.DecideApproval(ctx, admin, ap.ID, true)
	if err != nil || decided.Status != "executed" {
		t.Fatalf("expected approved delete_cron_job executed, got %+v err=%v", decided, err)
	}

	// Verify MCP run_backup tool works cleanly over /mcp
	mcpPayload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      10,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "run_backup",
			"arguments": map[string]any{"name": "mcp-snap", "target_type": "system"},
		},
	})
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", bytes.NewReader(mcpPayload))
	req.Header.Set("Authorization", "Bearer "+cfg.AgentToken)
	req.Header.Set("Content-Type", "application/json")
	mcpResp, err := http.DefaultClient.Do(req)
	if err != nil || mcpResp.StatusCode != http.StatusOK {
		t.Fatalf("MCP run_backup failed: err=%v", err)
	}
	defer mcpResp.Body.Close()
	var rpcOut struct {
		Result struct {
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	_ = json.NewDecoder(mcpResp.Body).Decode(&rpcOut)
	if rpcOut.Result.IsError {
		t.Fatalf("MCP run_backup returned isError=true")
	}
}
