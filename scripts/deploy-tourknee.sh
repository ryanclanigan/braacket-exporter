#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

REMOTE_USER="${REMOTE_USER:-ec2-user}"
REMOTE_HOST="${REMOTE_HOST:-54.242.153.45}"
REMOTE_SSH_KEY="${REMOTE_SSH_KEY:-$HOME/personal/ryan-blog/NewKong.pem}"
REMOTE_APP_DIR="${REMOTE_APP_DIR:-/home/ec2-user/tourknee}"
REMOTE_SRC_DIR="${REMOTE_SRC_DIR:-$REMOTE_APP_DIR/src}"
LEAGUE_SLUG="${LEAGUE_SLUG:-comelee}"
PATH_PREFIX="${PATH_PREFIX:-/tourknee}"

PATH_PREFIX="${PATH_PREFIX%/}"
PATH_PREFIX_NO_SLASH="$PATH_PREFIX"
if [[ -z "$PATH_PREFIX_NO_SLASH" ]]; then
  echo "PATH_PREFIX cannot be empty" >&2
  exit 1
fi

mkdir -p "$ROOT_DIR/.tmp"
STAGE_DIR="$(mktemp -d "$ROOT_DIR/.tmp/deploy-tourknee.XXXXXX")"
trap 'rm -rf "$STAGE_DIR"' EXIT

cp "$ROOT_DIR/ops/run-prod.sh" "$STAGE_DIR/run-prod.sh"
cp "$ROOT_DIR/ops/run-sync.sh" "$STAGE_DIR/run-sync.sh"

sed \
  -e "s|__APP_DIR__|$REMOTE_APP_DIR|g" \
  -e "s|__LEAGUE_SLUG__|$LEAGUE_SLUG|g" \
  "$ROOT_DIR/ops/tourknee.service" > "$STAGE_DIR/tourknee.service"

sed \
  -e "s|__PATH_PREFIX_NO_SLASH__|$PATH_PREFIX_NO_SLASH|g" \
  -e "s|__PATH_PREFIX__|$PATH_PREFIX|g" \
  "$ROOT_DIR/ops/tourknee.nginx.conf" > "$STAGE_DIR/tourknee.nginx.conf"

chmod +x "$STAGE_DIR/run-prod.sh" "$STAGE_DIR/run-sync.sh"

ssh -i "$REMOTE_SSH_KEY" "$REMOTE_USER@$REMOTE_HOST" "mkdir -p '$REMOTE_APP_DIR/data' '$REMOTE_SRC_DIR'"
rsync -av --progress -e "ssh -i $REMOTE_SSH_KEY" "$STAGE_DIR/" "$REMOTE_USER@$REMOTE_HOST:$REMOTE_APP_DIR/"
rsync -av --delete --progress \
  --exclude '.git' \
  --exclude '.cache' \
  --exclude '.tmp' \
  --exclude 'data' \
  --exclude 'node_modules' \
  --exclude 'test-results' \
  -e "ssh -i $REMOTE_SSH_KEY" \
  "$ROOT_DIR/" "$REMOTE_USER@$REMOTE_HOST:$REMOTE_SRC_DIR/"

ssh -i "$REMOTE_SSH_KEY" "$REMOTE_USER@$REMOTE_HOST" "
  set -euo pipefail
  sudo dnf install -y golang gcc sqlite-devel
  mkdir -p '$REMOTE_APP_DIR/bin' '$REMOTE_APP_DIR/.cache/go-build'
  cd '$REMOTE_SRC_DIR'
  GOCACHE='$REMOTE_APP_DIR/.cache/go-build' go build -o '$REMOTE_APP_DIR/bin/tourknee-server' ./cmd/server
  GOCACHE='$REMOTE_APP_DIR/.cache/go-build' go build -o '$REMOTE_APP_DIR/bin/tourknee-sync' ./cmd/sync
  chmod +x '$REMOTE_APP_DIR/run-prod.sh' '$REMOTE_APP_DIR/run-sync.sh' '$REMOTE_APP_DIR/bin/tourknee-server' '$REMOTE_APP_DIR/bin/tourknee-sync'
  sudo install -m 644 '$REMOTE_APP_DIR/tourknee.service' /etc/systemd/system/tourknee.service
  sudo install -m 644 '$REMOTE_APP_DIR/tourknee.nginx.conf' /etc/nginx/default.d/tourknee.conf
  sudo systemctl daemon-reload
  sudo systemctl enable tourknee
  sudo systemctl restart tourknee
  sudo nginx -t
  if pgrep -x nginx >/dev/null 2>&1; then
    if [ -f /run/nginx.pid ]; then
      sudo nginx -s reload
    else
      sudo kill -HUP \"\$(pgrep -o -x nginx)\"
    fi
  else
    sudo systemctl enable nginx
    sudo systemctl start nginx
  fi
  sudo systemctl status tourknee --no-pager -l | sed -n '1,80p'
"

echo "Tourknee deployed to https://lanigan.xyz$PATH_PREFIX/"
