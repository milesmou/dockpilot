#!/usr/bin/env bash
set -euo pipefail

# ==============================================================================
# DockPilot One-Click Installer (Linux amd64 / arm64)
# Supports interactive mode, silent env-var mode, China Docker mirrors,
# GitHub Releases (public or private via GITHUB_TOKEN), custom URL, or local bin.
# ==============================================================================

REPO="${DOCKPILOT_REPO:-milesmou/dockpilot}"
VERSION="${DOCKPILOT_VERSION:-latest}"
BINARY_URL="${DOCKPILOT_BINARY_URL:-}"
LOCAL_BIN="${DOCKPILOT_LOCAL_BIN:-}"
GH_PROXY="${DOCKPILOT_GH_PROXY:-https://ghfast.top/}"
NON_INTERACTIVE="${DOCKPILOT_NON_INTERACTIVE:-0}"

INSTALL_BIN="/usr/local/bin/dockpilot"
DPCTL_BIN="/usr/local/bin/dpctl"
ENV_FILE="/etc/dockpilot.env"
SERVICE_FILE="/etc/systemd/system/dockpilot.service"

# Colors
C_RESET='\033[0m'
C_BLUE='\033[1;34m'
C_GREEN='\033[1;32m'
C_YELLOW='\033[1;33m'
C_RED='\033[1;31m'
C_CYAN='\033[1;36m'

info()  { echo -e "${C_BLUE}[DockPilot]${C_RESET} $*"; }
ok()    { echo -e "${C_GREEN}[OK]${C_RESET} $*"; }
warn()  { echo -e "${C_YELLOW}[WARN]${C_RESET} $*"; }
fatal() { echo -e "${C_RED}[ERROR]${C_RESET} $*" >&2; exit 1; }

usage() {
  cat <<'EOF'
DockPilot One-Click Installer

Usage:
  bash install.sh [options]

Options:
  --local-bin <path>    Install from an already-uploaded local Linux binary (offline/private friendly)
  --binary-url <url>    Download binary from a custom direct URL (e.g. Aliyun OSS / R2 / internal server)
  --version <tag>       Release tag to download from GitHub Releases (default: latest)
  --no-proxy            Disable China GitHub download proxy
  --yes                 Non-interactive mode (use defaults or DOCKPILOT_* env vars)
  -h, --help            Show this help

Environment overrides:
  DOCKPILOT_PORT, DOCKPILOT_DATA_DIR, DOCKPILOT_BASE_DOMAIN, DOCKPILOT_PUBLIC_URL,
  DOCKPILOT_ADMIN_TOKEN, DOCKPILOT_AGENT_TOKEN, DOCKPILOT_FEISHU_WEBHOOK,
  DOCKPILOT_FEISHU_SECRET, GITHUB_TOKEN (for private GitHub repo releases)
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --local-bin)   LOCAL_BIN="$2"; shift 2 ;;
    --binary-url)  BINARY_URL="$2"; shift 2 ;;
    --version)     VERSION="$2"; shift 2 ;;
    --no-proxy)    GH_PROXY=""; shift ;;
    --yes|-y)      NON_INTERACTIVE="1"; shift ;;
    -h|--help)     usage; exit 0 ;;
    *)             fatal "Unknown option: $1 (use --help)" ;;
  esac
done

require_root() {
  if [[ "${EUID:-$(id -u)}" -ne 0 ]]; then
    fatal "请使用 root 权限运行安装脚本：sudo bash install.sh"
  fi
}

detect_arch() {
  local raw
  raw="$(uname -m)"
  case "$raw" in
    x86_64|amd64)   ARCH="amd64" ;;
    aarch64|arm64)  ARCH="arm64" ;;
    *)              fatal "暂不支持的 CPU 架构: ${raw} (仅支持 amd64 / arm64)" ;;
  esac
  if [[ "$(uname -s)" != "Linux" ]]; then
    fatal "本一键脚本仅适用于 Linux 服务器"
  fi
}

gen_token() {
  local prefix="$1"
  if command -v openssl >/dev/null 2>&1; then
    echo "${prefix}_$(openssl rand -hex 16)"
  else
    echo "${prefix}_$(tr -dc 'a-f0-9' </dev/urandom | head -c 32)"
  fi
}

detect_public_ip() {
  local ip=""
  for url in "https://api.ipify.org" "https://ip.sb" "https://ifconfig.me"; do
    ip="$(curl -4 -fsSL --max-time 3 "$url" 2>/dev/null | tr -d '[:space:]' || true)"
    if [[ "$ip" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
      echo "$ip"
      return
    fi
  done
  hostname -I 2>/dev/null | awk '{print $1}' || echo "127.0.0.1"
}

prompt_val() {
  local prompt="$1"
  local default_val="$2"
  local var_out=""
  if [[ "$NON_INTERACTIVE" == "1" ]] || [[ ! -t 0 && ! -r /dev/tty ]]; then
    echo "$default_val"
    return
  fi
  read -r -p "${prompt} [默认: ${default_val}]: " var_out </dev/tty || true
  if [[ -z "$var_out" ]]; then
    echo "$default_val"
  else
    echo "$var_out"
  fi
}

install_docker_if_needed() {
  if command -v docker >/dev/null 2>&1; then
    ok "检测到已安装 Docker: $(docker --version)"
  else
    info "未检测到 Docker，正在使用中国大陆镜像源自动安装 Docker Engine..."
    if command -v curl >/dev/null 2>&1; then
      curl -fsSL https://get.docker.com | DOWNLOAD_URL="https://mirrors.aliyun.com/docker-ce" sh || \
      curl -fsSL https://mirrors.aliyun.com/docker-ce/linux/ubuntu/gpg >/dev/null 2>&1 || true
    else
      fatal "请先安装 curl (apt install -y curl 或 yum install -y curl)"
    fi
    command -v docker >/dev/null 2>&1 || fatal "Docker 自动安装失败，请先手动安装 Docker 后重跑本脚本"
    systemctl enable --now docker >/dev/null 2>&1 || true
    ok "Docker 安装完成"
  fi

  # Configure mainland China registry-mirrors if daemon.json not present
  if [[ ! -f /etc/docker/daemon.json ]]; then
    info "写入中国大陆 Docker 镜像加速源到 /etc/docker/daemon.json ..."
    mkdir -p /etc/docker
    cat > /etc/docker/daemon.json <<'EOF'
{
  "registry-mirrors": [
    "https://docker.1ms.run",
    "https://docker.m.daocloud.io",
    "https://docker.xuanyuan.me"
  ]
}
EOF
    systemctl daemon-reload >/dev/null 2>&1 || true
    systemctl restart docker >/dev/null 2>&1 || true
    ok "Docker 大陆加速源配置已生效"
  else
    info "保留已有 /etc/docker/daemon.json 配置（DockPilot 运行时也会自动优先走大陆加速源）"
  fi
}

download_binary() {
  local tmp_bin="/tmp/dockpilot-install-${ARCH}"
  rm -f "$tmp_bin"

  # 1. Local binary path (best for private repos or offline transfer)
  if [[ -n "$LOCAL_BIN" ]]; then
    [[ -f "$LOCAL_BIN" ]] || fatal "指定的本地二进制文件不存在: ${LOCAL_BIN}"
    info "使用本地二进制安装: ${LOCAL_BIN}"
    cp "$LOCAL_BIN" "$tmp_bin"
  elif [[ -n "$BINARY_URL" ]]; then
    info "正在从自定义地址下载 DockPilot: ${BINARY_URL}"
    curl -fL --progress-bar "$BINARY_URL" -o "$tmp_bin" || fatal "下载失败: ${BINARY_URL}"
  else
    # 2. GitHub Releases download (supports GITHUB_TOKEN for private repos or China proxy for public)
    local asset_name="dockpilot-linux-${ARCH}"
    if [[ -n "${GITHUB_TOKEN:-}" ]]; then
      info "检测到 GITHUB_TOKEN，正在通过 GitHub API 拉取私有仓库 Release (${REPO}@${VERSION})..."
      local api_url="https://api.github.com/repos/${REPO}/releases/latest"
      if [[ "$VERSION" != "latest" ]]; then
        api_url="https://api.github.com/repos/${REPO}/releases/tags/${VERSION}"
      fi
      local release_json asset_id
      release_json="$(curl -fsSL -H "Authorization: Bearer ${GITHUB_TOKEN}" -H "Accept: application/vnd.github+json" "$api_url")" \
        || fatal "无法获取 GitHub Release，请确认已发布 Release 且 GITHUB_TOKEN 具有 repo 权限，或使用 --local-bin / --binary-url"
      asset_id="$(echo "$release_json" | grep -B3 "\"name\": \"${asset_name}\"" | grep '"id":' | head -n1 | tr -dc '0-9' || true)"
      [[ -n "$asset_id" ]] || fatal "Release 中未找到资产 ${asset_name}"
      curl -fL --progress-bar \
        -H "Authorization: Bearer ${GITHUB_TOKEN}" \
        -H "Accept: application/octet-stream" \
        "https://api.github.com/repos/${REPO}/releases/assets/${asset_id}" \
        -o "$tmp_bin" || fatal "下载私有 Release 资产失败"
    else
      local raw_url
      if [[ "$VERSION" == "latest" ]]; then
        raw_url="https://github.com/${REPO}/releases/latest/download/${asset_name}"
      else
        raw_url="https://github.com/${REPO}/releases/download/${VERSION}/${asset_name}"
      fi
      local target_url="${GH_PROXY}${raw_url}"
      info "正在下载 DockPilot (${asset_name})..."
      if ! curl -fL --progress-bar "$target_url" -o "$tmp_bin"; then
        if [[ -n "$GH_PROXY" ]]; then
          warn "代理下载失败，尝试直连 GitHub..."
          curl -fL --progress-bar "$raw_url" -o "$tmp_bin" || fatal "下载失败。若仓库为私有库，请传入 GITHUB_TOKEN，或使用 --local-bin / --binary-url"
        else
          fatal "下载失败。若仓库为私有库，请传入 GITHUB_TOKEN，或使用 --local-bin / --binary-url"
        fi
      fi
    fi
  fi

  chmod +x "$tmp_bin"
  systemctl stop dockpilot >/dev/null 2>&1 || true
  mv -f "$tmp_bin" "$INSTALL_BIN"
  ok "DockPilot 二进制已安装到 ${INSTALL_BIN}"
}

setup_caddy_and_dirs() {
  info "初始化目录 ${DATA_DIR} 与 Docker 内网 dockpilot_net ..."
  mkdir -p "${DATA_DIR}/caddy/sites" "${DATA_DIR}/caddy/logs" "${DATA_DIR}/apps" "${DATA_DIR}/www" "${DATA_DIR}/backups" "${DATA_DIR}/archive"

  if ! docker network inspect dockpilot_net >/dev/null 2>&1; then
    docker network create dockpilot_net >/dev/null
  fi

  if [[ ! -f "${DATA_DIR}/caddy/Caddyfile" ]]; then
    cat > "${DATA_DIR}/caddy/Caddyfile" <<'EOF'
{
	log {
		output file /var/log/caddy/access.log {
			roll_size 20mb
			roll_keep 5
		}
		format json
	}
}

import /etc/caddy/sites/*.caddy
EOF
  fi

  cat > "${DATA_DIR}/caddy/docker-compose.yml" <<EOF
services:
  caddy:
    image: caddy:2.9-alpine
    container_name: dockpilot-caddy
    restart: unless-stopped
    ports:
      - "80:80"
      - "443:443"
      - "443:443/udp"
    volumes:
      - ${DATA_DIR}/caddy/Caddyfile:/etc/caddy/Caddyfile:ro
      - ${DATA_DIR}/caddy/sites:/etc/caddy/sites:ro
      - ${DATA_DIR}/caddy/logs:/var/log/caddy
      - ${DATA_DIR}/www:/srv/www:ro
      - caddy_data:/data
      - caddy_config:/config
    networks:
      - dockpilot_net

volumes:
  caddy_data:
  caddy_config:

networks:
  dockpilot_net:
    name: dockpilot_net
    external: true
EOF

  if ! docker image inspect caddy:2.9-alpine >/dev/null 2>&1; then
    info "通过大陆加速源拉取 caddy:2.9-alpine ..."
    local pulled=0
    for m in docker.1ms.run docker.m.daocloud.io docker.xuanyuan.me; do
      if docker pull "${m}/library/caddy:2.9-alpine"; then
        docker tag "${m}/library/caddy:2.9-alpine" caddy:2.9-alpine
        docker rmi "${m}/library/caddy:2.9-alpine" >/dev/null 2>&1 || true
        pulled=1
        break
      fi
    done
    if [[ "$pulled" -eq 0 ]]; then
      docker pull caddy:2.9-alpine || warn "拉取 Caddy 镜像失败，请检查网络或 80/443 端口占用后手动执行 docker compose up -d"
    fi
  fi

  if docker compose -f "${DATA_DIR}/caddy/docker-compose.yml" up -d; then
    ok "Caddy 反向代理容器 (dockpilot-caddy) 已启动"
  else
    warn "dockpilot-caddy 启动失败（常见原因：宿主机 80/443 端口被旧 Nginx 占用）。停掉旧服务后执行 dpctl restart 即可。"
  fi
}

write_env_and_service() {
  if [[ -f "$ENV_FILE" ]]; then
    warn "检测到已有配置文件 ${ENV_FILE}，保留原配置（跳过覆盖 Token）"
    # shellcheck disable=SC1090
    source "$ENV_FILE"
    PORT="${DOCKPILOT_ADDR##*:}"
    ADMIN_TOKEN="${DOCKPILOT_ADMIN_TOKEN:-}"
    AGENT_TOKEN="${DOCKPILOT_AGENT_TOKEN:-}"
    BASE_DOMAIN="${DOCKPILOT_BASE_DOMAIN:-$BASE_DOMAIN}"
    PUBLIC_URL="${DOCKPILOT_PUBLIC_URL:-http://${SERVER_IP}:${PORT}}"
  else
    cat > "$ENV_FILE" <<EOF
DOCKPILOT_ADDR=0.0.0.0:${PORT}
DOCKPILOT_DATA_DIR=${DATA_DIR}
DOCKPILOT_BASE_DOMAIN=${BASE_DOMAIN}
DOCKPILOT_DOCKER_NETWORK=dockpilot_net
DOCKPILOT_RUNTIME=docker
DOCKPILOT_CADDY_CONTAINER=dockpilot-caddy
DOCKPILOT_PUBLIC_URL=${PUBLIC_URL}
DOCKPILOT_ADMIN_TOKEN=${ADMIN_TOKEN}
DOCKPILOT_AGENT_TOKEN=${AGENT_TOKEN}
DOCKPILOT_FEISHU_WEBHOOK=${FEISHU_WEBHOOK}
DOCKPILOT_FEISHU_SECRET=${FEISHU_SECRET}
DOCKPILOT_IMAGE_MIRRORS=docker.1ms.run,docker.m.daocloud.io,docker.xuanyuan.me
DOCKPILOT_GHCR_MIRROR=ghcr.m.daocloud.io
DOCKPILOT_MONITOR_INTERVAL=30s
DOCKPILOT_DISK_THRESHOLD=85
DOCKPILOT_MEM_THRESHOLD=90
DOCKPILOT_TLS_WARN_DAYS=14
EOF
    chmod 600 "$ENV_FILE"
    ok "配置文件已写入 ${ENV_FILE} (权限 600)"
  fi

  cat > "$SERVICE_FILE" <<EOF
[Unit]
Description=DockPilot - Lightweight Agent-Friendly Docker Control Plane
After=network-online.target docker.service
Requires=docker.service

[Service]
Type=simple
User=root
WorkingDirectory=${DATA_DIR}
EnvironmentFile=${ENV_FILE}
ExecStart=${INSTALL_BIN}
Restart=always
RestartSec=3
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
EOF

  systemctl daemon-reload
  systemctl enable --now dockpilot
  sleep 1
  if systemctl is-active --quiet dockpilot; then
    ok "DockPilot 服务已启动并设置开机自启"
  else
    journalctl -u dockpilot -n 20 --no-pager || true
    fatal "DockPilot 启动失败，请查看上方日志"
  fi
}

install_dpctl() {
  cat > "$DPCTL_BIN" <<'DPCTL_EOF'
#!/usr/bin/env bash
set -euo pipefail

ENV_FILE="/etc/dockpilot.env"
SERVICE_NAME="dockpilot"

load_env() {
  if [[ -f "$ENV_FILE" ]]; then
    # shellcheck disable=SC1090
    source "$ENV_FILE"
  fi
}

cmd_info() {
  load_env
  local port="${DOCKPILOT_ADDR##*:}"
  local ip
  ip="$(curl -4 -fsSL --max-time 2 https://api.ipify.org 2>/dev/null || hostname -I | awk '{print $1}')"
  cat <<EOF
============================================================
  DockPilot 面板信息
  外网地址   : http://${ip}:${port}
  配置地址   : ${DOCKPILOT_PUBLIC_URL:-http://${ip}:${port}}
  MCP 端点   : ${DOCKPILOT_PUBLIC_URL:-http://${ip}:${port}}/mcp
  数据目录   : ${DOCKPILOT_DATA_DIR:-/srv/dockpilot}
  泛解析域名 : *.${DOCKPILOT_BASE_DOMAIN:-api.example.com}
  AdminToken : ${DOCKPILOT_ADMIN_TOKEN:-<未配置>}
  AgentToken : ${DOCKPILOT_AGENT_TOKEN:-<未配置>}
============================================================
EOF
}

cmd_status() {
  echo "==> DockPilot Service:"
  systemctl status "$SERVICE_NAME" --no-pager -l | head -n 15 || true
  echo ""
  echo "==> Caddy Reverse Proxy:"
  docker ps -a --filter "name=dockpilot-caddy" --format "table {{.Names}}\t{{.Status}}\t{{.Ports}}" || true
}

cmd_reset_token() {
  load_env
  local target="${1:-admin}"
  local new_tok
  if command -v openssl >/dev/null 2>&1; then
    new_tok="dp_${target}_$(openssl rand -hex 16)"
  else
    new_tok="dp_${target}_$(tr -dc 'a-f0-9' </dev/urandom | head -c 32)"
  fi
  if [[ "$target" == "admin" ]]; then
    sed -i "s|^DOCKPILOT_ADMIN_TOKEN=.*|DOCKPILOT_ADMIN_TOKEN=${new_tok}|" "$ENV_FILE"
  elif [[ "$target" == "agent" ]]; then
    sed -i "s|^DOCKPILOT_AGENT_TOKEN=.*|DOCKPILOT_AGENT_TOKEN=${new_tok}|" "$ENV_FILE"
  else
    echo "用法: dpctl reset-token [admin|agent]" >&2; exit 1
  fi
  systemctl restart "$SERVICE_NAME"
  echo "已重置 ${target} token 并重启服务：${new_tok}"
}

cmd_uninstall() {
  load_env
  local purge="${1:-}"
  echo "正在停止并移除 DockPilot 服务..."
  systemctl disable --now "$SERVICE_NAME" >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/dockpilot.service /usr/local/bin/dockpilot
  systemctl daemon-reload
  if [[ "$purge" == "--purge" ]]; then
    local data_dir="${DOCKPILOT_DATA_DIR:-/srv/dockpilot}"
    docker compose -f "${data_dir}/caddy/docker-compose.yml" down >/dev/null 2>&1 || true
    rm -rf "$data_dir" "$ENV_FILE" /usr/local/bin/dpctl
    echo "已彻底清理 DockPilot 与数据目录 ${data_dir}"
  else
    rm -f /usr/local/bin/dpctl
    echo "已卸载 DockPilot 程序；业务容器、Caddy 与数据目录 (${DOCKPILOT_DATA_DIR:-/srv/dockpilot}) 已安全保留。"
  fi
}

case "${1:-help}" in
  info)        cmd_info ;;
  status)      cmd_status ;;
  start)       systemctl start "$SERVICE_NAME" && echo "DockPilot started" ;;
  stop)        systemctl stop "$SERVICE_NAME" && echo "DockPilot stopped" ;;
  restart)     load_env; systemctl restart "$SERVICE_NAME"; docker compose -f "${DOCKPILOT_DATA_DIR:-/srv/dockpilot}/caddy/docker-compose.yml" up -d >/dev/null 2>&1 || true; echo "DockPilot & Caddy restarted" ;;
  logs)        journalctl -u "$SERVICE_NAME" -f -n "${2:-100}" ;;
  reset-token) cmd_reset_token "${2:-admin}" ;;
  uninstall)   cmd_uninstall "${2:-}" ;;
  *)
    cat <<'HELP'
DockPilot 管理工具 (dpctl)

常用命令:
  dpctl info                  查看面板地址、AdminToken、AgentToken 与 MCP 端点
  dpctl status                查看 DockPilot 与 Caddy 容器运行状态
  dpctl restart               重启 DockPilot 与 Caddy
  dpctl stop / start          停止 / 启动 DockPilot
  dpctl logs [行数]           实时查看 DockPilot 日志
  dpctl reset-token [admin|agent]  重置管理员或 Agent 令牌
  dpctl uninstall [--purge]   卸载 DockPilot（默认保留业务数据，--purge 彻底清理）
HELP
    ;;
esac
DPCTL_EOF
  chmod +x "$DPCTL_BIN"
  ok "命令行管理工具 dpctl 已安装到 ${DPCTL_BIN}"
}

print_summary() {
  echo ""
  echo -e "${C_GREEN}======================================================================${C_RESET}"
  echo -e "${C_GREEN}  🎉 DockPilot 安装成功！${C_RESET}"
  echo -e "${C_GREEN}======================================================================${C_RESET}"
  echo -e "  ${C_CYAN}面板访问地址${C_RESET} : http://${SERVER_IP}:${PORT}"
  echo -e "  ${C_CYAN}原生 MCP 端点${C_RESET}: ${PUBLIC_URL}/mcp"
  echo -e "  ${C_CYAN}数据根目录${C_RESET}   : ${DATA_DIR}"
  echo -e "  ${C_CYAN}泛解析主域名${C_RESET} : *.${BASE_DOMAIN}"
  echo -e "  ${C_YELLOW}AdminToken${C_RESET}   : ${ADMIN_TOKEN}"
  echo -e "  ${C_YELLOW}AgentToken${C_RESET}   : ${AGENT_TOKEN}"
  echo -e "${C_GREEN}----------------------------------------------------------------------${C_RESET}"
  echo -e "  1. 请在云服务器安全组放行端口：${C_YELLOW}80 / 443 / ${PORT}${C_RESET}"
  echo -e "  2. 在 DNS 控制台添加泛解析 A 记录：${C_CYAN}*.${BASE_DOMAIN} -> ${SERVER_IP}${C_RESET}"
  echo -e "  3. 随时输入 ${C_GREEN}dpctl info${C_RESET} 查看令牌，输入 ${C_GREEN}dpctl${C_RESET} 查看全部运维命令"
  echo -e "${C_GREEN}======================================================================${C_RESET}"
  echo ""
}

main() {
  require_root
  detect_arch

  echo -e "${C_CYAN}"
  echo "  ____             _    ____  _ _       _   "
  echo " |  _ \  ___   ___| | _|  _ \(_) | ___ | |_ "
  echo " | | | |/ _ \ / __| |/ / |_) | | |/ _ \| __|"
  echo " | |_| | (_) | (__|   <|  __/| | | (_) | |_ "
  echo " |____/ \___/ \___|_|\_\_|   |_|_|\___/ \__|"
  echo -e "  Agent-First Docker Control Plane (${ARCH})${C_RESET}"
  echo ""

  SERVER_IP="$(detect_public_ip)"
  PORT="$(prompt_val '面板监听端口' "${DOCKPILOT_PORT:-8090}")"
  DATA_DIR="$(prompt_val '数据持久化目录' "${DOCKPILOT_DATA_DIR:-/srv/dockpilot}")"
  BASE_DOMAIN="$(prompt_val '泛解析主域名 (如 api.example.com)' "${DOCKPILOT_BASE_DOMAIN:-api.example.com}")"
  PUBLIC_URL="${DOCKPILOT_PUBLIC_URL:-http://${SERVER_IP}:${PORT}}"
  FEISHU_WEBHOOK="$(prompt_val '飞书告警 Webhook (可选，回车跳过)' "${DOCKPILOT_FEISHU_WEBHOOK:-}")"
  FEISHU_SECRET="${DOCKPILOT_FEISHU_SECRET:-}"
  ADMIN_TOKEN="${DOCKPILOT_ADMIN_TOKEN:-$(gen_token dp_admin)}"
  AGENT_TOKEN="${DOCKPILOT_AGENT_TOKEN:-$(gen_token dp_agent)}"

  install_docker_if_needed
  download_binary
  setup_caddy_and_dirs
  write_env_and_service
  install_dpctl
  print_summary
}

main "$@"
