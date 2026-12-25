# DockPilot Architecture & Design Spec

## 1. Design Goals

1. **Thin Control Plane, Zero Reinvention**:
   - **Caddy** handles all HTTP/HTTPS traffic, Let's Encrypt issuance/renewal, and zero-downtime reloads.
   - **Docker Engine** handles container isolation, restarts, logs, and compose stacks.
   - **DockPilot** only manages declarative metadata, deployment orchestration, health checks, alerting, approvals, and the Agent MCP / Web UI surface.
2. **Traffic Isolation (Failure Domain Separation)**:
   - DockPilot never proxies production API traffic. Restarting or upgrading DockPilot has zero impact on live APIs.
   - Managed containers join the shared internal bridge network (`dockpilot_net`) and do **not** publish host ports, preventing port collisions and accidental bypass of Caddy.
3. **Agent-First Ergonomics**:
   - Compact, deterministic MCP tools with strict input validation (`^[a-z][a-z0-9-]{1,39}$`).
   - Built-in secret redaction on all logs and diagnostics.
   - Structured `diagnose_app` report that distinguishes DNS/TLS issues, Caddy routing errors, and container crashes/OOM in one call.
   - L0 (read) / L1 (safe mutation with auto-rollback) / L2 (human-approved destructive change) permission tiers.

## 2. Server Directory Layout

```text
/srv/dockpilot/
├── dockpilot.db                 # SQLite state (apps, revisions, approvals, alerts, audit_logs)
├── caddy/
│   ├── docker-compose.yml       # Caddy reverse proxy container (ports 80/443 -> dockpilot_net)
│   ├── Caddyfile                # Master config: JSON access log + import /etc/caddy/sites/*.caddy
│   ├── logs/access.log          # Structured JSON access logs read by diagnose_app
│   └── sites/                   # Isolated per-app route files (1 app = 1 file)
│       ├── orders.caddy
│       └── users.caddy
├── apps/
│   └── <app-name>/
│       ├── .env                 # Mode 0600, never exposed in plaintext to agents
│       └── compose.yaml         # Only for compose-mode apps
├── www/                         # Static website roots (mounted read-only into Caddy at /srv/www)
│   └── <site-name>/
│       └── index.html
└── archive/                     # Soft-deleted apps/sites moved here instead of rm -rf
```

## 3. SQLite Schema Overview

- `apps`: core app definition (`id`, `name`, `mode` [`image`|`compose`], `image`, `compose_yaml`, `internal_port`, `service_name`, `domain`, `health_path`, `env_json`, `status`, `current_revision`, `prev_revision`, `created_at`, `updated_at`)
- `revisions`: immutable deployment history snapshots (`id`, `app_id`, `version`, `mode`, `image`, `compose_yaml`, `status` [`deploying`|`active`|`failed`|`rolled_back`], `message`, `actor`, `created_at`)
- `approvals`: L2 human-in-the-loop queue (`id`, `action`, `target_app`, `payload_json`, `reason`, `requested_by`, `status` [`pending`|`approved`|`rejected`|`executed`|`failed`], `decision_by`, `result_message`, `created_at`, `decided_at`)
- `alert_rules` / `alert_events`: monitoring history, active firing states, cooldown timestamps, and Feishu delivery outcomes
- `audit_logs`: full timeline of human and agent actions (`actor_type`, `actor_id`, `action`, `target`, `risk_level`, `params_json`, `status`, `summary`, `duration_ms`, `created_at`)
- `settings`: key-value config (Feishu webhook URL & secret, base domain, alert thresholds)
- `sites`: unified website routes (`proxy` | `static` | `redirect`, domain + aliases, linked app or custom upstream, auto HTTPS, gzip/zstd, CORS, SPA fallback, BasicAuth bcrypt hash, max body size, custom headers, extra Caddy snippet, enabled flag)

## 4. MCP Tools (`POST /mcp`, JSON-RPC 2.0)

| Tool | Risk | Description |
| :--- | :--- | :--- |
| `list_apps` | L0 | List all managed applications with status, mode, domain, and active version |
| `get_app` | L0 | Fetch detailed config & recent revisions (env values masked) |
| `create_app` | L1 | Create an `image` or `compose` app, auto-assign `<name>.<base_domain>` (or custom domain), validate/reload Caddy, start & probe health |
| `deploy_app` | L1 | Deploy new image tag or compose YAML, run health probe, auto-rollback on failure |
| `rollback_app` | L1 | Roll back an app to its previous working revision |
| `restart_app` | L1 | Restart an app's container(s) and confirm health |
| `bind_domain` | L1 | Bind/update domain for an app, run `caddy validate` + `reload`, verify TLS |
| `diagnose_app` | L0 | Aggregate container status, OOM/exit code, health probe, Caddy 5xx logs, masked app errors, host stats & root-cause hints |
| `get_logs` | L0 | Retrieve filtered, secret-masked recent container logs |
| `get_host_health` | L0 | Host CPU, RAM, disk usage, Docker overview, and domain TLS certificate expiry days |
| `delete_app` | L2 | Queue a human approval request to archive/remove an app (notifies Feishu immediately) |
| `list_sites` | L0 | List all managed websites (proxy/static/redirect) with TLS cert status and enabled state |
| `get_site` | L0 | Inspect website details, rendered Caddyfile, live TLS status, recent 5xx errors & static files |
| `create_site` | L1 | Create a proxy, static (SPA), or 301/302 redirect website with automatic Caddy HTTPS (`dry_run` supported) |
| `update_site` | L1 | Update site domains, aliases, upstream, CORS/Gzip/BasicAuth/enabled state with validate + reload |
| `delete_site` | L2 | Queue a human approval request to remove/archive a website (notifies Feishu immediately) |
| `list_local_images` | L0 | List all local Docker images on the host with repo tags, size MB, and apps using them |
| `prune_images` | L1 | Prune dangling/unused Docker images on the host to reclaim disk space |

## 5. Alerting & Feishu Integration

Background monitor runs every 30s (configurable):
- **App health check**: probes internal container endpoint (or domain). Fires alert after N consecutive failures (default 3); sends green **Resolved** card when healthy again.
- **Container crash / OOM**: detects unexpected exit / OOMKilled immediately.
- **Host pressure**: alerts when disk > 85% or memory > 90%.
- **TLS expiry**: checks X.509 certificate validity on bound HTTPS domains and alerts if < 14 days remain.
- **L2 Approval card**: sends an orange interactive Feishu card whenever an AI Agent requests a destructive action (`delete_app`).
