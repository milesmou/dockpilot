package api

import (
	"crypto/subtle"
	"encoding/json"
	"io/fs"
	"net/http"
	"strings"

	"dockpilot/internal/config"
	"dockpilot/internal/mcp"
	"dockpilot/internal/service"
	"dockpilot/internal/ui"
)

type Server struct {
	cfg  *config.Config
	orch *service.Orchestrator
	mcp  *mcp.Server
}

func NewServer(cfg *config.Config, orch *service.Orchestrator) *Server {
	return &Server{
		cfg:  cfg,
		orch: orch,
		mcp:  mcp.NewServer(orch),
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Public health probe for DockPilot itself
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":           true,
			"runtime_mode": s.orch.Runtime().Mode(),
		})
	})

	// Public CI/CD Deploy Webhook (authenticated via per-app secret webhook token)
	mux.HandleFunc("POST /api/webhooks/deploy/{name}", s.handleWebhookDeploy)

	// Native MCP endpoint (accepts Agent or Admin Bearer token)
	mux.HandleFunc("POST /mcp", s.requireAuth(false, func(w http.ResponseWriter, r *http.Request, actor service.Actor) {
		s.mcp.HandleHTTP(w, r, actor)
	}))

	// Auth verification endpoint for Web UI login
	mux.HandleFunc("GET /api/auth/me", s.requireAuth(false, func(w http.ResponseWriter, r *http.Request, actor service.Actor) {
		writeJSON(w, http.StatusOK, map[string]any{
			"actor_type":   actor.Type,
			"actor_id":     actor.ID,
			"runtime_mode": s.orch.Runtime().Mode(),
			"base_domain":  s.orch.Notifier().Settings().BaseDomain,
		})
	}))

	// Core API endpoints
	mux.HandleFunc("GET /api/overview", s.requireAuth(false, s.handleOverview))
	mux.HandleFunc("GET /api/apps", s.requireAuth(false, s.handleListApps))
	mux.HandleFunc("POST /api/apps", s.requireAuth(false, s.handleCreateApp))
	mux.HandleFunc("GET /api/apps/{name}", s.requireAuth(false, s.handleGetApp))
	mux.HandleFunc("POST /api/apps/{name}/deploy", s.requireAuth(false, s.handleDeployApp))
	mux.HandleFunc("POST /api/apps/{name}/rollback", s.requireAuth(false, s.handleRollbackApp))
	mux.HandleFunc("POST /api/apps/{name}/restart", s.requireAuth(false, s.handleRestartApp))
	mux.HandleFunc("PUT /api/apps/{name}/domain", s.requireAuth(false, s.handleBindDomain))
	mux.HandleFunc("GET /api/apps/{name}/diagnose", s.requireAuth(false, s.handleDiagnoseApp))
	mux.HandleFunc("GET /api/apps/{name}/logs", s.requireAuth(false, s.handleGetLogs))
	mux.HandleFunc("GET /api/apps/{name}/webhook", s.requireAuth(true, s.handleGetAppWebhook))
	mux.HandleFunc("POST /api/apps/{name}/webhook/rotate", s.requireAuth(true, s.handleRotateAppWebhook))
	mux.HandleFunc("DELETE /api/apps/{name}", s.requireAuth(false, s.handleDeleteApp))

	// Website Management (Sites)
	mux.HandleFunc("GET /api/sites", s.requireAuth(false, s.handleListSites))
	mux.HandleFunc("POST /api/sites", s.requireAuth(false, s.handleCreateSite))
	mux.HandleFunc("GET /api/sites/{name}", s.requireAuth(false, s.handleGetSite))
	mux.HandleFunc("PUT /api/sites/{name}", s.requireAuth(false, s.handleUpdateSite))
	mux.HandleFunc("DELETE /api/sites/{name}", s.requireAuth(false, s.handleDeleteSite))
	mux.HandleFunc("POST /api/sites/{name}/upload", s.requireAuth(false, s.handleUploadStaticZip))

	// Local Docker Images Management
	mux.HandleFunc("GET /api/images", s.requireAuth(false, s.handleListImages))
	mux.HandleFunc("POST /api/images/load", s.requireAuth(false, s.handleLoadImageTar))
	mux.HandleFunc("POST /api/images/prune", s.requireAuth(false, s.handlePruneImages))
	mux.HandleFunc("DELETE /api/images/{ref...}", s.requireAuth(true, s.handleRemoveImage))

	// Cron Jobs
	mux.HandleFunc("GET /api/cron", s.requireAuth(false, s.handleListCronJobs))
	mux.HandleFunc("POST /api/cron", s.requireAuth(false, s.handleCreateCronJob))
	mux.HandleFunc("PUT /api/cron/{name}", s.requireAuth(false, s.handleUpdateCronJob))
	mux.HandleFunc("POST /api/cron/{name}/run", s.requireAuth(false, s.handleRunCronJob))
	mux.HandleFunc("DELETE /api/cron/{name}", s.requireAuth(false, s.handleDeleteCronJob))
	mux.HandleFunc("GET /api/cron/runs", s.requireAuth(false, s.handleListCronRuns))

	// Backups & S3/OSS/R2 Off-site Sync
	mux.HandleFunc("GET /api/backups", s.requireAuth(false, s.handleListBackups))
	mux.HandleFunc("POST /api/backups/run", s.requireAuth(false, s.handleRunBackup))
	mux.HandleFunc("GET /api/backups/{id}/download", s.requireAuth(true, s.handleDownloadBackup))
	mux.HandleFunc("DELETE /api/backups/{id}", s.requireAuth(true, s.handleDeleteBackup))
	mux.HandleFunc("GET /api/backups/config", s.requireAuth(true, s.handleGetBackupConfig))
	mux.HandleFunc("PUT /api/backups/config", s.requireAuth(true, s.handleSaveBackupConfig))
	mux.HandleFunc("POST /api/backups/test-s3", s.requireAuth(true, s.handleTestBackupS3))

	// Governance & Approvals
	mux.HandleFunc("GET /api/approvals", s.requireAuth(false, s.handleListApprovals))
	mux.HandleFunc("POST /api/approvals/{id}/approve", s.requireAuth(true, s.handleApproveAction))
	mux.HandleFunc("POST /api/approvals/{id}/reject", s.requireAuth(true, s.handleRejectAction))
	mux.HandleFunc("GET /api/audit", s.requireAuth(false, s.handleListAudit))

	// Alerts & Settings
	mux.HandleFunc("GET /api/alerts", s.requireAuth(false, s.handleListAlerts))
	mux.HandleFunc("POST /api/alerts/test", s.requireAuth(true, s.handleTestAlert))
	mux.HandleFunc("GET /api/settings", s.requireAuth(true, s.handleGetSettings))
	mux.HandleFunc("PUT /api/settings", s.requireAuth(true, s.handleSaveSettings))

	// Embedded Web UI SPA
	mux.Handle("/", s.uiHandler())

	return withCORS(mux)
}

type authedHandler func(w http.ResponseWriter, r *http.Request, actor service.Actor)

func (s *Server) requireAuth(adminOnly bool, next authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := extractToken(r)
		if token == "" {
			writeError(w, http.StatusUnauthorized, "missing Bearer token")
			return
		}

		var actor service.Actor
		switch {
		case secureEqual(token, s.cfg.AdminToken):
			actor = service.Actor{Type: "admin", ID: "admin"}
		case secureEqual(token, s.cfg.AgentToken):
			actor = service.Actor{Type: "agent", ID: "mcp-agent"}
		default:
			writeError(w, http.StatusUnauthorized, "invalid token")
			return
		}

		if adminOnly && actor.Type != "admin" {
			writeError(w, http.StatusForbidden, "admin permission required")
			return
		}
		next(w, r, actor)
	}
}

func extractToken(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	if x := strings.TrimSpace(r.Header.Get("X-API-Key")); x != "" {
		return x
	}
	return ""
}

func secureEqual(a, b string) bool {
	if len(a) != len(b) || len(a) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func (s *Server) uiHandler() http.Handler {
	distFS, err := ui.FS()
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]string{"message": "DockPilot API running (UI not embedded)"})
		})
	}
	fileServer := http.FileServer(http.FS(distFS))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/mcp" {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		cleanPath := strings.TrimPrefix(r.URL.Path, "/")
		if cleanPath == "" {
			cleanPath = "index.html"
		}
		if _, err := fs.Stat(distFS, cleanPath); err == nil {
			fileServer.ServeHTTP(w, r)
			return
		}
		// SPA fallback to index.html
		if indexBytes, err := fs.ReadFile(distFS, "index.html"); err == nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(indexBytes)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{
			"service": "DockPilot",
			"hint":    "Frontend assets not built yet. Run `npm --prefix web run build` and rebuild Go binary.",
		})
	})
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-API-Key")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
