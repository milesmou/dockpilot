#!/usr/bin/env bash
set -euo pipefail

# Quick Linux bootstrap script for DockPilot + Caddy
DATA_DIR="${DOCKPILOT_DATA_DIR:-/srv/dockpilot}"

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

echo "==> Starting Caddy container"
docker compose -f deploy/caddy/docker-compose.yml up -d

echo "==> Done! Now configure /etc/dockpilot.env and start dockpilot."
