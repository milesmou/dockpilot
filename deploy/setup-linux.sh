#!/usr/bin/env bash
set -euo pipefail

# Quick Linux bootstrap script for DockPilot + Caddy (with China mainland Docker mirrors)
DATA_DIR="${DOCKPILOT_DATA_DIR:-/srv/dockpilot}"

echo "==> Checking Docker mainland China registry-mirrors (/etc/docker/daemon.json)"
if [ ! -f /etc/docker/daemon.json ]; then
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
  echo "==> Wrote China registry-mirrors to /etc/docker/daemon.json, reloading Docker..."
  systemctl daemon-reload || true
  systemctl restart docker || true
else
  echo "==> /etc/docker/daemon.json already exists; keeping existing Docker daemon config."
fi

echo "==> Preparing directories in ${DATA_DIR}"
mkdir -p "${DATA_DIR}/caddy/sites" "${DATA_DIR}/caddy/logs" "${DATA_DIR}/apps" "${DATA_DIR}/www" "${DATA_DIR}/archive"

if ! docker network inspect dockpilot_net >/dev/null 2>&1; then
  echo "==> Creating Docker network dockpilot_net"
  docker network create dockpilot_net
fi

if [ ! -f "${DATA_DIR}/caddy/Caddyfile" ]; then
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

echo "==> Pulling Caddy image via mainland mirrors (with fallback)"
if ! docker image inspect caddy:2.9-alpine >/dev/null 2>&1; then
  for MIRROR in docker.1ms.run docker.m.daocloud.io docker.xuanyuan.me; do
    if docker pull "${MIRROR}/library/caddy:2.9-alpine"; then
      docker tag "${MIRROR}/library/caddy:2.9-alpine" caddy:2.9-alpine
      docker rmi "${MIRROR}/library/caddy:2.9-alpine" >/dev/null 2>&1 || true
      break
    fi
  done
fi

echo "==> Starting Caddy container"
docker compose -f deploy/caddy/docker-compose.yml up -d

echo "==> Done! Now configure /etc/dockpilot.env and start dockpilot."
