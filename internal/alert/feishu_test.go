package alert

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"dockpilot/internal/store"
)

func TestFeishuSignAndCardDelivery(t *testing.T) {
	var received map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Errorf("decode feishu payload: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"msg":"success"}`))
	}))
	defer srv.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	n := NewNotifier(st, store.AlertSettings{
		FeishuWebhook:   srv.URL,
		FeishuSecret:    "my-secret-key",
		BaseDomain:      "api.example.com",
		DiskThreshold:   85,
		MemThreshold:    90,
		TLSWarnDays:     14,
		CooldownMinutes: 10,
	})

	if err := n.SendTest(context.Background()); err != nil {
		t.Fatalf("SendTest failed: %v", err)
	}
	if received["msg_type"] != "interactive" {
		t.Fatalf("expected interactive card, got %v", received["msg_type"])
	}
	if received["sign"] == "" || received["timestamp"] == "" {
		t.Fatalf("expected Feishu signature and timestamp, got %+v", received)
	}

	events, err := st.ListAlertEvents(10)
	if err != nil || len(events) != 1 || !events[0].Delivered {
		t.Fatalf("expected 1 delivered alert event, got %+v (err=%v)", events, err)
	}
}
