#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
STAMP="$(date +%Y%m%d-%H%M%S)"

REMOTE_USER="${REMOTE_USER:-ec2-user}"
REMOTE_HOST="${REMOTE_HOST:-54.242.153.45}"
REMOTE_SSH_KEY="${REMOTE_SSH_KEY:-$HOME/personal/ryan-blog/NewKong.pem}"
REMOTE_APP_DIR="${REMOTE_APP_DIR:-/home/ec2-user/tourknee}"
REMOTE_DB_PATH="${REMOTE_DB_PATH:-$REMOTE_APP_DIR/data/braacket.sqlite}"
REMOTE_COOKIE_JAR_PATH="${REMOTE_COOKIE_JAR_PATH:-$REMOTE_APP_DIR/data/braacket-cookies.json}"
REMOTE_SERVICE="${REMOTE_SERVICE:-tourknee}"

LOCAL_DB_PATH="${LOCAL_DB_PATH:-$ROOT_DIR/data/braacket.sqlite}"
LOCAL_COOKIE_JAR_PATH="${LOCAL_COOKIE_JAR_PATH:-$ROOT_DIR/data/braacket-cookies.json}"
BACKUP_DIR="${BACKUP_DIR:-$ROOT_DIR/.tmp/tourknee-db-sync}"

INCLUDE_COOKIE_JAR=0
FORCE=0

usage() {
  cat <<'EOF'
Usage:
  scripts/sync-tourknee-db.sh pull [--include-cookie-jar]
  scripts/sync-tourknee-db.sh push --force [--include-cookie-jar]

Modes:
  pull  Treat the remote DB as source of truth and replace the local DB.
  push  Restore the remote DB from a local copy. Requires --force.

Options:
  --force               Authorize a remote database replacement in push mode.
  --include-cookie-jar  Sync the cookie jar alongside the SQLite DB.

Environment overrides:
  REMOTE_USER
  REMOTE_HOST
  REMOTE_SSH_KEY
  REMOTE_APP_DIR
  REMOTE_DB_PATH
  REMOTE_COOKIE_JAR_PATH
  REMOTE_SERVICE
  LOCAL_DB_PATH
  LOCAL_COOKIE_JAR_PATH
  BACKUP_DIR
EOF
}

if [[ $# -lt 1 ]]; then
  usage
  exit 1
fi

if [[ "${1:-}" == "-h" || "${1:-}" == "--help" ]]; then
  usage
  exit 0
fi

mode="$1"
shift

while [[ $# -gt 0 ]]; do
  case "$1" in
    --force)
      FORCE=1
      ;;
    --include-cookie-jar)
      INCLUDE_COOKIE_JAR=1
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "Unknown argument: $1" >&2
      usage
      exit 1
      ;;
  esac
  shift
done

case "$mode" in
  pull)
    if [[ "$FORCE" -eq 1 ]]; then
      echo "--force is only supported with push." >&2
      exit 1
    fi
    ;;
  push)
    if [[ "$FORCE" -ne 1 ]]; then
      echo "Production is the source of truth. To replace its database, run push --force." >&2
      exit 1
    fi
    ;;
  *)
    echo "Unknown mode: $mode" >&2
    usage
    exit 1
    ;;
esac

mkdir -p "$BACKUP_DIR"

remote_ssh() {
  ssh -i "$REMOTE_SSH_KEY" "$REMOTE_USER@$REMOTE_HOST" "$@"
}

backup_local_db() {
  if [[ -f "$LOCAL_DB_PATH" ]]; then
    mkdir -p "$(dirname "$LOCAL_DB_PATH")"
    sqlite3 "$LOCAL_DB_PATH" ".backup '$BACKUP_DIR/local-before-$STAMP.sqlite'"
  fi
}

backup_remote_db() {
  remote_ssh "
    set -euo pipefail
    mkdir -p '$REMOTE_APP_DIR/backups'
    if [ -f '$REMOTE_DB_PATH' ]; then
      sqlite3 '$REMOTE_DB_PATH' '.backup '\''$REMOTE_APP_DIR/backups/remote-before-$STAMP.sqlite'\'''
    fi
  "
}

pull_remote_db() {
  mkdir -p "$(dirname "$LOCAL_DB_PATH")"
  remote_ssh "
    set -euo pipefail
    mkdir -p '$REMOTE_APP_DIR/backups'
    sqlite3 '$REMOTE_DB_PATH' '.backup '\''$REMOTE_APP_DIR/backups/export-$STAMP.sqlite'\'''
  "
  rsync -av -e "ssh -i $REMOTE_SSH_KEY" \
    "$REMOTE_USER@$REMOTE_HOST:$REMOTE_APP_DIR/backups/export-$STAMP.sqlite" \
    "$BACKUP_DIR/remote-export-$STAMP.sqlite"
  mv "$BACKUP_DIR/remote-export-$STAMP.sqlite" "$LOCAL_DB_PATH"
}

push_local_db() {
  mkdir -p "$(dirname "$LOCAL_DB_PATH")"
  sqlite3 "$LOCAL_DB_PATH" ".backup '$BACKUP_DIR/local-export-$STAMP.sqlite'"
  rsync -av -e "ssh -i $REMOTE_SSH_KEY" \
    "$BACKUP_DIR/local-export-$STAMP.sqlite" \
    "$REMOTE_USER@$REMOTE_HOST:$REMOTE_APP_DIR/backups/local-export-$STAMP.sqlite"
  remote_ssh "
    set -euo pipefail
    sudo systemctl stop '$REMOTE_SERVICE'
    mv '$REMOTE_APP_DIR/backups/local-export-$STAMP.sqlite' '$REMOTE_DB_PATH'
    sudo systemctl start '$REMOTE_SERVICE'
  "
}

pull_remote_cookie_jar() {
  if [[ "$INCLUDE_COOKIE_JAR" -ne 1 ]]; then
    return
  fi
  mkdir -p "$(dirname "$LOCAL_COOKIE_JAR_PATH")"
  if [[ -f "$LOCAL_COOKIE_JAR_PATH" ]]; then
    cp "$LOCAL_COOKIE_JAR_PATH" "$BACKUP_DIR/local-before-$STAMP-cookies.json"
  fi
  rsync -av -e "ssh -i $REMOTE_SSH_KEY" \
    "$REMOTE_USER@$REMOTE_HOST:$REMOTE_COOKIE_JAR_PATH" \
    "$LOCAL_COOKIE_JAR_PATH"
}

push_local_cookie_jar() {
  if [[ "$INCLUDE_COOKIE_JAR" -ne 1 ]]; then
    return
  fi
  if [[ ! -f "$LOCAL_COOKIE_JAR_PATH" ]]; then
    echo "Local cookie jar not found: $LOCAL_COOKIE_JAR_PATH" >&2
    exit 1
  fi
  remote_ssh "
    set -euo pipefail
    mkdir -p '$REMOTE_APP_DIR/backups'
    if [ -f '$REMOTE_COOKIE_JAR_PATH' ]; then
      cp '$REMOTE_COOKIE_JAR_PATH' '$REMOTE_APP_DIR/backups/remote-before-$STAMP-cookies.json'
    fi
  "
  rsync -av -e "ssh -i $REMOTE_SSH_KEY" \
    "$LOCAL_COOKIE_JAR_PATH" \
    "$REMOTE_USER@$REMOTE_HOST:$REMOTE_COOKIE_JAR_PATH"
}

if [[ "$mode" == "pull" ]]; then
  backup_local_db
  pull_remote_db
  pull_remote_cookie_jar
  echo "Pulled remote Tourknee state into local files."
  echo "Local DB: $LOCAL_DB_PATH"
  if [[ "$INCLUDE_COOKIE_JAR" -eq 1 ]]; then
    echo "Local cookie jar: $LOCAL_COOKIE_JAR_PATH"
  fi
  exit 0
fi

if [[ ! -f "$LOCAL_DB_PATH" ]]; then
  echo "Local DB not found: $LOCAL_DB_PATH" >&2
  exit 1
fi

backup_remote_db
push_local_db
push_local_cookie_jar
echo "Pushed local Tourknee state to remote."
echo "Remote DB: $REMOTE_DB_PATH"
if [[ "$INCLUDE_COOKIE_JAR" -eq 1 ]]; then
  echo "Remote cookie jar: $REMOTE_COOKIE_JAR_PATH"
fi
