package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"dockpilot/internal/service"
	"dockpilot/internal/store"
)

const ProtocolVersion = "2025-03-26"

type Server struct {
	orch *service.Orchestrator
}

func NewServer(orch *service.Orchestrator) *Server {
	return &Server{orch: orch}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id,omitempty"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func (s *Server) HandleHTTP(w http.ResponseWriter, r *http.Request, actor service.Actor) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req rpcRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeRPC(w, rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "invalid JSON: " + err.Error()}})
		return
	}

	switch req.Method {
	case "initialize":
		writeRPC(w, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": ProtocolVersion,
				"capabilities": map[string]any{
					"tools": map[string]any{"listChanged": false},
				},
				"serverInfo": map[string]any{
					"name":    "dockpilot",
					"version": "0.1.0",
				},
			},
		})
	case "notifications/initialized":
		w.WriteHeader(http.StatusAccepted)
	case "ping":
		writeRPC(w, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}})
	case "tools/list":
		writeRPC(w, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": s.toolList()},
		})
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			writeRPC(w, rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "invalid params: " + err.Error()}})
			return
		}
		res, isErr := s.callTool(r.Context(), actor, p.Name, p.Arguments)
		textBytes, _ := json.MarshalIndent(res, "", "  ")
		writeRPC(w, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": string(textBytes)},
				},
				"isError": isErr,
			},
		})
	default:
		writeRPC(w, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		})
	}
}

func (s *Server) toolList() []toolDefinition {
	return []toolDefinition{
		{
			Name:        "list_apps",
			Description: "[L0 Read] List all managed Docker API apps with status, mode (image/compose), domain, and current revision.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "get_app",
			Description: "[L0 Read] Get details and revision history for an app (sensitive env vars are automatically masked).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"name"},
				"properties": map[string]any{
					"name": map[string]any{"type": "string", "description": "App name (lowercase alphanumeric and hyphens)"},
				},
			},
		},
		{
			Name:        "create_app",
			Description: "[L1 Write] Provision a new Docker API app (image or compose mode), bind wildcard/custom domain in Caddy with automatic HTTPS, start container(s), and run health probe. Supports dry_run=true.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"name"},
				"properties": map[string]any{
					"name":          map[string]any{"type": "string", "description": "Unique app name (^[a-z][a-z0-9-]{1,39}$)"},
					"description":   map[string]any{"type": "string"},
					"mode":          map[string]any{"type": "string", "enum": []string{"image", "compose"}},
					"image":         map[string]any{"type": "string", "description": "Docker image (remote or local tag, required when mode=image)"},
					"pull_policy":   map[string]any{"type": "string", "enum": []string{"if-not-present", "never", "always"}, "default": "if-not-present", "description": "Use 'never' for strictly local images (docker build / docker load), 'if-not-present' to prefer local, or 'always' to pull remote"},
					"compose_yaml":  map[string]any{"type": "string", "description": "Docker Compose YAML (required when mode=compose)"},
					"service_name":  map[string]any{"type": "string", "description": "Primary HTTP service name inside compose.yaml"},
					"internal_port": map[string]any{"type": "integer", "default": 8000},
					"domain":        map[string]any{"type": "string", "description": "Optional; defaults to <name>.<base_domain>"},
					"path_prefix":   map[string]any{"type": "string", "default": "/", "description": "Optional path prefix (e.g. /api/orders) to share one domain across multiple apps/sites"},
					"strip_prefix":  map[string]any{"type": "boolean", "default": false, "description": "Strip path_prefix before proxying to the container"},
					"health_path":   map[string]any{"type": "string", "default": "/health"},
					"env":           map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
					"dry_run":       map[string]any{"type": "boolean", "default": false},
				},
			},
		},
		{
			Name:        "deploy_app",
			Description: "[L1 Write] Deploy a new Docker image tag or updated compose_yaml to an existing app. Automatically probes health and rolls back to previous revision on failure.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"name"},
				"properties": map[string]any{
					"name":         map[string]any{"type": "string"},
					"image":        map[string]any{"type": "string"},
					"pull_policy":  map[string]any{"type": "string", "enum": []string{"if-not-present", "never", "always"}},
					"compose_yaml": map[string]any{"type": "string"},
					"env":          map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
					"message":      map[string]any{"type": "string", "description": "Release note"},
					"dry_run":      map[string]any{"type": "boolean", "default": false},
				},
			},
		},
		{
			Name:        "rollback_app",
			Description: "[L1 Write] Roll back an app to its previous working revision (or a specific revision number).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"name"},
				"properties": map[string]any{
					"name":    map[string]any{"type": "string"},
					"version": map[string]any{"type": "integer", "description": "Optional revision number; omit to roll back to previous revision"},
				},
			},
		},
		{
			Name:        "restart_app",
			Description: "[L1 Write] Restart an app's Docker container(s) and verify health.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"name"},
				"properties": map[string]any{
					"name": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "bind_domain",
			Description: "[L1 Write] Bind or change the domain of an app, validate Caddyfile, zero-downtime reload Caddy, and check TLS certificate.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"name", "domain"},
				"properties": map[string]any{
					"name":   map[string]any{"type": "string"},
					"domain": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "diagnose_app",
			Description: "[L0 Read] Run one-shot structured troubleshooting: container status, OOM/exit code, internal health probe, TLS status, Caddy recent 5xx errors, masked error logs, host metrics, and root-cause hints.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"name"},
				"properties": map[string]any{
					"name": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "get_logs",
			Description: "[L0 Read] Fetch recent container logs for an app (automatically redacted for secrets) with optional keyword filter.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"name"},
				"properties": map[string]any{
					"name":    map[string]any{"type": "string"},
					"tail":    map[string]any{"type": "integer", "default": 100},
					"keyword": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "get_host_health",
			Description: "[L0 Read] Inspect server CPU, memory, disk usage, managed container count, and TLS certificate expiry for all domains.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "delete_app",
			Description: "[L2 Approval Required] Request deletion/archival of an app. When called by an AI Agent, creates a pending human approval ticket and sends a Feishu notification instead of deleting immediately.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"name"},
				"properties": map[string]any{
					"name":   map[string]any{"type": "string"},
					"reason": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "list_sites",
			Description: "[L0 Read] List all managed websites (reverse proxy, static sites, redirects) with domains, aliases, HTTPS TLS certificate status, and enabled state.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "get_site",
			Description: "[L0 Read] Get detailed website configuration, rendered Caddyfile, live TLS certificate status, recent 5xx errors, and static files list.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"name"},
				"properties": map[string]any{
					"name": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "create_site",
			Description: "[L1 Write] Create a website (proxy to a managed Docker app or custom upstream, static site with SPA fallback, or 301/302 redirect) with automatic Caddy HTTPS, validation, and zero-downtime reload. Supports dry_run=true.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"name", "type"},
				"properties": map[string]any{
					"name":            map[string]any{"type": "string", "description": "Unique site name (^[a-z][a-z0-9-]{1,39}$)"},
					"description":     map[string]any{"type": "string"},
					"type":            map[string]any{"type": "string", "enum": []string{"proxy", "static", "redirect"}},
					"domain":          map[string]any{"type": "string", "description": "Optional; defaults to <name>.<base_domain>"},
					"aliases":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"path_prefix":     map[string]any{"type": "string", "default": "/", "description": "Path prefix (e.g. /, /api/orders, /docs); multiple sites can share the same domain with distinct path_prefix values"},
					"strip_prefix":    map[string]any{"type": "boolean", "default": false, "description": "Strip path_prefix before forwarding to upstream or serving static root"},
					"app_name":        map[string]any{"type": "string", "description": "Link to an existing managed Docker app (for proxy)"},
					"upstream":        map[string]any{"type": "string", "description": "Custom upstream address e.g. container:8080 (for proxy)"},
					"health_path":     map[string]any{"type": "string"},
					"redirect_url":    map[string]any{"type": "string", "description": "Target URL (for redirect)"},
					"redirect_code":   map[string]any{"type": "integer", "enum": []int{301, 302}},
					"auto_https":      map[string]any{"type": "boolean", "default": true},
					"enable_gzip":     map[string]any{"type": "boolean", "default": true},
					"spa_fallback":    map[string]any{"type": "boolean", "default": true},
					"cors_enabled":    map[string]any{"type": "boolean", "default": false},
					"max_body_mb":     map[string]any{"type": "integer", "default": 0},
					"basic_auth_user": map[string]any{"type": "string"},
					"basic_auth_pass": map[string]any{"type": "string"},
					"custom_headers":  map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
					"extra_caddy":     map[string]any{"type": "string"},
					"dry_run":         map[string]any{"type": "boolean", "default": false},
				},
			},
		},
		{
			Name:        "update_site",
			Description: "[L1 Write] Update website domain, aliases, upstream, CORS/Gzip/SPA/HTTPS settings, or toggle enabled/disabled. Automatically validates and reloads Caddy.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"name"},
				"properties": map[string]any{
					"name":          map[string]any{"type": "string"},
					"description":   map[string]any{"type": "string"},
					"domain":        map[string]any{"type": "string"},
					"aliases":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"path_prefix":   map[string]any{"type": "string"},
					"strip_prefix":  map[string]any{"type": "boolean"},
					"app_name":      map[string]any{"type": "string"},
					"upstream":      map[string]any{"type": "string"},
					"redirect_url":  map[string]any{"type": "string"},
					"redirect_code": map[string]any{"type": "integer"},
					"auto_https":    map[string]any{"type": "boolean"},
					"enable_gzip":   map[string]any{"type": "boolean"},
					"spa_fallback":  map[string]any{"type": "boolean"},
					"cors_enabled":  map[string]any{"type": "boolean"},
					"max_body_mb":   map[string]any{"type": "integer"},
					"enabled":       map[string]any{"type": "boolean"},
					"extra_caddy":   map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "delete_site",
			Description: "[L2 Approval Required] Request deletion of a website. When called by an AI Agent, creates a pending human approval ticket and sends a Feishu notification.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"name"},
				"properties": map[string]any{
					"name":   map[string]any{"type": "string"},
					"reason": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "list_local_images",
			Description: "[L0 Read] List all local Docker images present on the host (repo tags, image ID, size MB, created time, and apps using each image). Useful before deploying with pull_policy='never'.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "prune_images",
			Description: "[L1 Write] Prune dangling/unused Docker images on the host to reclaim disk space safely.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "list_cron_jobs",
			Description: "[L0 Read] List all scheduled cron jobs (HTTP, docker_exec, prune_images, backup) with last run status and next scheduled time.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "create_cron_job",
			Description: "[L1 Write] Create a scheduled cron job using 5-field cron (e.g. '0 3 * * *') or @daily/@hourly/@every 30m. Supports http, docker_exec, prune_images, and backup actions.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"name", "schedule", "type"},
				"properties": map[string]any{
					"name":           map[string]any{"type": "string", "description": "Unique job name (^[a-z][a-z0-9-]{1,39}$)"},
					"description":    map[string]any{"type": "string"},
					"schedule":       map[string]any{"type": "string", "description": "5-field cron or @hourly/@daily/@weekly/@every 10m"},
					"type":           map[string]any{"type": "string", "enum": []string{"http", "docker_exec", "prune_images", "backup"}},
					"payload":        map[string]any{"type": "object", "description": "Action-specific parameters (url/method for http; container/shell_cmd for docker_exec; target_type for backup)"},
					"notify_on_fail": map[string]any{"type": "boolean", "default": true},
				},
			},
		},
		{
			Name:        "run_cron_job",
			Description: "[L1 Write] Trigger a scheduled cron job immediately and return its execution result and output.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"name"},
				"properties": map[string]any{
					"name": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "delete_cron_job",
			Description: "[L2 Approval Required] Request deletion of a cron job. When called by an AI Agent, queues a human approval ticket and sends a Feishu card.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"name"},
				"properties": map[string]any{
					"name":   map[string]any{"type": "string"},
					"reason": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "list_backups",
			Description: "[L0 Read] List recent system/database/directory backups with archive sizes and off-site S3/OSS/R2 sync status.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "run_backup",
			Description: "[L1 Write] Trigger an immediate backup (system hot SQLite+Caddy+env snapshot, postgres, mysql, redis, or data dir) and auto-sync to configured S3/OSS/R2.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"target_type"},
				"properties": map[string]any{
					"name":        map[string]any{"type": "string"},
					"target_type": map[string]any{"type": "string", "enum": []string{"system", "postgres", "mysql", "redis", "dir"}},
					"container":   map[string]any{"type": "string", "description": "Container name for postgres/mysql/redis"},
					"db_user":     map[string]any{"type": "string"},
					"db_password": map[string]any{"type": "string"},
					"db_name":     map[string]any{"type": "string"},
					"dir_path":    map[string]any{"type": "string", "description": "Relative path inside data dir for dir backup"},
				},
			},
		},
	}
}

func (s *Server) callTool(ctx context.Context, actor service.Actor, name string, rawArgs json.RawMessage) (any, bool) {
	if len(rawArgs) == 0 {
		rawArgs = []byte("{}")
	}
	switch name {
	case "list_apps":
		apps, err := s.orch.Store().ListApps()
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		masked := make([]store.App, 0, len(apps))
		for _, a := range apps {
			masked = append(masked, a.MaskedCopy())
		}
		return map[string]any{"apps": masked, "count": len(masked)}, false

	case "get_app":
		var p struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(rawArgs, &p); err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		app, err := s.orch.Store().GetAppByName(p.Name)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		revs, _ := s.orch.Store().ListRevisions(app.ID, 10)
		return map[string]any{"app": app.MaskedCopy(), "revisions": revs}, false

	case "create_app":
		var in service.CreateAppInput
		if err := json.Unmarshal(rawArgs, &in); err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		res, err := s.orch.CreateApp(ctx, actor, in)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		return res, false

	case "deploy_app":
		var in service.DeployAppInput
		if err := json.Unmarshal(rawArgs, &in); err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		res, err := s.orch.DeployApp(ctx, actor, in)
		if err != nil {
			return map[string]any{"error": err.Error(), "detail": res}, true
		}
		return res, false

	case "rollback_app":
		var p struct {
			Name    string `json:"name"`
			Version int    `json:"version"`
		}
		if err := json.Unmarshal(rawArgs, &p); err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		res, err := s.orch.RollbackApp(ctx, actor, p.Name, p.Version)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		return res, false

	case "restart_app":
		var p struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(rawArgs, &p); err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		health, err := s.orch.RestartApp(ctx, actor, p.Name)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		return map[string]any{"app": p.Name, "health": health}, false

	case "bind_domain":
		var p struct {
			Name   string `json:"name"`
			Domain string `json:"domain"`
		}
		if err := json.Unmarshal(rawArgs, &p); err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		app, tlsSt, err := s.orch.BindDomain(ctx, actor, p.Name, p.Domain)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		return map[string]any{"app": app, "tls": tlsSt}, false

	case "diagnose_app":
		var p struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(rawArgs, &p); err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		report, err := s.orch.DiagnoseApp(ctx, actor, p.Name)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		return report, false

	case "get_logs":
		var p struct {
			Name    string `json:"name"`
			Tail    int    `json:"tail"`
			Keyword string `json:"keyword"`
		}
		if err := json.Unmarshal(rawArgs, &p); err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		logs, err := s.orch.GetLogs(ctx, actor, p.Name, p.Tail, p.Keyword)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		return map[string]any{"app": p.Name, "logs": logs}, false

	case "get_host_health":
		res, err := s.orch.GetHostHealth(ctx)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		return res, false

	case "delete_app":
		var p struct {
			Name   string `json:"name"`
			Reason string `json:"reason"`
		}
		if err := json.Unmarshal(rawArgs, &p); err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		ap, deleted, err := s.orch.RequestDeleteApp(ctx, actor, p.Name, p.Reason)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		if deleted {
			return map[string]any{"status": "deleted", "app": p.Name}, false
		}
		return map[string]any{
			"status":      "pending_approval",
			"approval_id": ap.ID,
			"message":     fmt.Sprintf("L2 safety gate triggered: human approval required to delete %s (Feishu notification sent).", p.Name),
		}, false

	case "list_sites":
		list, err := s.orch.ListSites(ctx)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		return map[string]any{"sites": list, "count": len(list)}, false

	case "get_site":
		var p struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(rawArgs, &p); err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		detail, err := s.orch.GetSiteDetail(ctx, p.Name)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		return detail, false

	case "create_site":
		var in service.CreateSiteInput
		if err := json.Unmarshal(rawArgs, &in); err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		res, err := s.orch.CreateSite(ctx, actor, in)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		return res, false

	case "update_site":
		var p struct {
			Name string `json:"name"`
			service.UpdateSiteInput
		}
		if err := json.Unmarshal(rawArgs, &p); err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		res, err := s.orch.UpdateSite(ctx, actor, p.Name, p.UpdateSiteInput)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		return res, false

	case "delete_site":
		var p struct {
			Name   string `json:"name"`
			Reason string `json:"reason"`
		}
		if err := json.Unmarshal(rawArgs, &p); err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		ap, deleted, err := s.orch.RequestDeleteSite(ctx, actor, p.Name, p.Reason)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		if deleted {
			return map[string]any{"status": "deleted", "site": p.Name}, false
		}
		return map[string]any{
			"status":      "pending_approval",
			"approval_id": ap.ID,
			"message":     fmt.Sprintf("L2 safety gate triggered: human approval required to delete site %s (Feishu notification sent).", p.Name),
		}, false

	case "list_local_images":
		imgs, err := s.orch.ListLocalImages(ctx)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		return map[string]any{"images": imgs, "count": len(imgs)}, false

	case "prune_images":
		res, err := s.orch.PruneLocalImages(ctx, actor)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		return res, false

	case "list_cron_jobs":
		jobs, err := s.orch.ListCronJobs()
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		return map[string]any{"jobs": jobs, "count": len(jobs)}, false

	case "create_cron_job":
		var in service.CreateCronJobInput
		if err := json.Unmarshal(rawArgs, &in); err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		job, err := s.orch.CreateCronJob(actor, in)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		return map[string]any{"job": job}, false

	case "run_cron_job":
		var p struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(rawArgs, &p); err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		run, err := s.orch.RunCronJobNow(ctx, actor, p.Name)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		return map[string]any{"run": run}, run.Status == "error"

	case "delete_cron_job":
		var p struct {
			Name   string `json:"name"`
			Reason string `json:"reason"`
		}
		if err := json.Unmarshal(rawArgs, &p); err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		ap, deleted, err := s.orch.RequestDeleteCronJob(ctx, actor, p.Name, p.Reason)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		if deleted {
			return map[string]any{"status": "deleted", "job": p.Name}, false
		}
		return map[string]any{
			"status":      "pending_approval",
			"approval_id": ap.ID,
			"message":     fmt.Sprintf("L2 safety gate triggered: human approval required to delete cron job %s.", p.Name),
		}, false

	case "list_backups":
		list, err := s.orch.ListBackups(50)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		return map[string]any{"backups": list, "count": len(list)}, false

	case "run_backup":
		var in service.RunBackupInput
		if err := json.Unmarshal(rawArgs, &in); err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		rec, err := s.orch.RunBackup(ctx, actor, in)
		if err != nil {
			return map[string]any{"error": err.Error(), "backup": rec}, true
		}
		return map[string]any{"backup": rec}, false

	default:
		return map[string]any{"error": "unknown tool: " + name}, true
	}
}

func writeRPC(w http.ResponseWriter, resp rpcResponse) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}
