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

全发行版自动适配（`amd64` & `arm64`），自动走阿里云源安装 Docker & Compose、写入大陆镜像加速源、拉起 Caddy 自动 HTTPS 容器、注册 `systemd` / `OpenRC` 开机自启并安装 `dpctl` 管理命令：

- **Debian 系**：Ubuntu / Debian / Kali / Linux Mint / Raspbian（`apt` + `systemd`）
- **RHEL & 国产云系**：CentOS / Rocky / AlmaLinux / Fedora / **Alibaba Cloud Linux 2&3** / **AnolisOS** / **Tencent OpenCloudOS 8&9** / **TencentOS** / **Huawei openEuler**（`dnf`/`yum` + `systemd`）
- **其他主流**：openSUSE / SLES（`zypper`）、Arch / Manjaro（`pacman`）、**Alpine Linux**（`apk` + `OpenRC`）

### 方式 1：公开仓库一键安装（中国大陆推荐，自动走代理加速）
```bash
curl -fsSL https://ghfast.top/https://raw.githubusercontent.com/milesmou/dockpilot/main/install.sh | sudo bash
```

**海外服务器直连安装：**
```bash
curl -fsSL https://raw.githubusercontent.com/milesmou/dockpilot/main/install.sh | sudo bash -s -- --no-proxy
```

### 方式 2：本地二进制 / 阿里云 OSS 直链安装（不依赖 GitHub 网络）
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
dpctl upgrade               # 在线平滑升级 DockPilot（不影响线上容器）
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
