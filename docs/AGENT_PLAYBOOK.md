# DockPilot AI Agent Operating Playbook

Use this playbook as a Skill or system instruction when connecting an AI Agent (Claude Code, Cursor, Antigravity, etc.) to DockPilot's `/mcp` endpoint.

## Core Rules

1. **Always inspect before mutating**:
   - Call `list_apps` or `get_app` first to check existing services, domains, and revisions.
   - For first-time creation or major Compose changes, call `create_app` / `deploy_app` with `dry_run: true` to validate schema and preview the generated Caddy route.
2. **Deployment workflow**:
   - Prefer immutable image tags (e.g. `ghcr.io/org/api:git-sha` or `v1.2.3`), never `:latest` in production.
   - `deploy_app` automatically runs health probes and rolls back on failure. If it reports `rolled_back: true`, immediately call `diagnose_app` and `get_logs` to inspect the failure before retrying.
3. **Troubleshooting workflow**:
   - Always call `diagnose_app(name)` **first** — it returns container status, OOM/exit code, internal health probe, TLS certificate validity, recent Caddy 5xx errors, masked app error logs, host resource pressure, and root-cause hints in a single compact JSON response.
   - Only call `get_logs(name, keyword=...)` if deeper log context is needed.
4. **Domain & HTTPS**:
   - Under wildcard DNS (`*.api.yourdomain.com`), omitting `domain` in `create_app` automatically assigns `<name>.<base_domain>` with Caddy automatic HTTPS.
   - To attach a custom domain, call `bind_domain(name, domain)` after verifying DNS points to the server.
5. **L2 Safety Gate**:
   - Never attempt workarounds to bypass human approval. Calling `delete_app` with an Agent token queues an approval ticket and notifies the operator on Feishu; report the `approval_id` to the user and wait for approval.
