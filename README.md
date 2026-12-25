# DockPilot

**Lightweight Single-Server Docker PaaS — Built for AI Agents & Humans.**

DockPilot is a single-binary Go + SQLite control plane with an embedded web dashboard, designed for running containerized API services on a single Linux server. It delegates reverse proxying and automatic HTTPS renewal to **Caddy**, container lifecycle to **Docker**, and exposes a native **Model Context Protocol (MCP)** endpoint (`/mcp`) tailored for AI Agents.

## Key Features

- **Ultra-Lightweight Single Binary**: Pure Go (`modernc.org/sqlite`, zero CGO) + embedded React dashboard (~25–40 MB RAM at idle).
- **Docker-Native Deployments**:
  - **Image mode**: Pull from GHCR / ACR / Docker Hub, attach to isolated internal Docker network (`dockpilot_net`), health-check, and **auto-rollback** on failure.
  - **Compose mode**: Manage multi-container API stacks (`compose.yaml`, e.g., API + Redis/DB) with revision snapshots and rollback.
- **Wildcard Domain + Automatic HTTPS (Caddy)**:
  - Configure `*.api.yourdomain.com` once at your DNS provider.
  - Creating an app automatically writes an isolated `/srv/dockpilot/caddy/sites/<app>.caddy` file, runs `caddy validate`, and performs a zero-downtime `caddy reload` with automatic Let's Encrypt issuance & renewal.
- **Agent-First Native MCP Server (`POST /mcp`)**:
  - 11 high-signal, schema-validated tools (not hundreds of noisy CRUD endpoints).
  - **`diagnose_app`**: One-call structured troubleshooting bundle (container status, OOM/exit code, internal vs external probe, Caddy 5xx logs, deduplicated & secret-masked app error logs, host resource pressure, root-cause hints).
  - **L0 / L1 / L2 Safety Gates**: Read-only (`L0`) and standard deploys (`L1`) execute smoothly; destructive actions (`L2`, e.g., `delete_app`) queue a human approval ticket and alert via Feishu.
  - **Automatic Secret Masking & Full Audit Trail**.
- **Built-in Monitoring & Feishu Alerting**:
  - 30s health probes, container crash/OOM detection, host CPU/RAM/disk alerts, and TLS certificate expiry checks (< 14 days).
  - Native **Feishu Bot Webhook** interactive cards with optional HMAC-SHA256 signing, cooldown deduplication, recovery notifications, and L2 approval alerts.

## Quick Start (Local Demo / Development)

DockPilot automatically runs with an in-memory **Mock Docker Runtime** (`DOCKPILOT_RUNTIME=mock`) when you want to preview the UI, MCP server, Caddyfile generation, and Feishu alerting locally on Windows/macOS without a Linux Docker host:

```bash
# 1. Start backend (with embedded UI or mock mode)
go run ./cmd/dockpilot --runtime mock --data-dir ./devdata --base-domain api.example.com

# 2. Open Web Dashboard
# http://127.0.0.1:8090
# Default Dev Admin Token: printed on startup (or set DOCKPILOT_ADMIN_TOKEN)
```

## Production Linux One-Click Install（宝塔 / 1Panel 同款一键安装）

支持 Ubuntu / Debian / CentOS / Rocky / Alma（`amd64` & `arm64`），自动检测并走国内源安装 Docker、写入大陆镜像加速源、拉起 Caddy 自动 HTTPS 容器、配置 systemd 开机自启并安装 `dpctl` 管理命令。

### 方式 1：公开 Release 一键安装（推送 `v0.1.0` tag 后自动生成 Release）
```bash
curl -fsSL https://ghfast.top/https://raw.githubusercontent.com/milesmou/dockpilot/main/install.sh | sudo bash
```

### 方式 2：私有仓库一键安装（携带 GitHub Token）
```bash
export GITHUB_TOKEN="ghp_你的Token"
curl -fsSL -H "Authorization: Bearer ${GITHUB_TOKEN}" \
  https://api.github.com/repos/milesmou/dockpilot/contents/install.sh \
  -H "Accept: application/vnd.github.raw" | sudo -E bash
```

### 方式 3：本地二进制 / 阿里云 OSS 直链安装（不依赖 GitHub 网络）
```bash
# 本地上传 dist/dockpilot-linux-amd64 和 install.sh 到服务器后执行：
sudo bash install.sh --local-bin ./dockpilot-linux-amd64

# 或者放到自己的阿里云 OSS / R2 直链：
sudo bash install.sh --binary-url https://your-bucket.oss-cn-hangzhou.aliyuncs.com/dockpilot-linux-amd64
```

### 安装后宿主机快捷命令（`dpctl`，对标 `1pctl` / `bt`）
```bash
dpctl info                  # 查看面板地址、AdminToken、AgentToken、MCP 端点
dpctl status                # 查看 DockPilot 与 Caddy 状态
dpctl restart               # 重启 DockPilot 与 Caddy
dpctl logs                  # 实时查看日志
dpctl reset-token admin     # 重置管理员或 agent 令牌
dpctl uninstall             # 卸载程序（默认保留 /srv/dockpilot 业务数据）
```

> 更多架构细节见 [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)。

## Connect an AI Agent (MCP)

Point Claude Code, Cursor, Claude Desktop, or any Streamable HTTP MCP client to:

```json
{
  "mcpServers": {
    "dockpilot": {
      "url": "https://panel.api.yourdomain.com/mcp",
      "headers": {
        "Authorization": "Bearer <DOCKPILOT_AGENT_TOKEN>"
      }
    }
  }
}
```
