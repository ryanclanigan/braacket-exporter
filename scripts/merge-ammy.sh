#!/usr/bin/env bash
# Run after deploying the multi-league server. Never copies a database over SSH.
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
case "${1:-}" in
  preview|apply) mode=$1; shift ;;
  *) echo "Usage: $0 preview SOURCE.sqlite [...] | apply REVIEWED_BUNDLE.json" >&2; exit 2 ;;
esac
host="${REMOTE_USER:-ec2-user}@${REMOTE_HOST:-54.242.153.45}"
key="${REMOTE_SSH_KEY:-$HOME/personal/ryan-blog/NewKong.pem}"
db="${REMOTE_DB_PATH:-/home/ec2-user/tourknee/data/braacket.sqlite}"
[[ "$db" =~ ^/[A-Za-z0-9_./-]+$ ]] || exit 2
opts=(-o BatchMode=yes -i "$key")
mkdir -p .tmp
work=$(mktemp -d .tmp/ammy-merge.XXXXXXXX)
if [[ $mode == preview ]]; then
  python3 scripts/merge-ammy.py export "$@" > "$work/events.json"
  echo "Bundle: $work/events.json"
else
  [[ $# == 1 && -f "$1" ]] || exit 2
  cp "$1" "$work/events.json"
  hash=$(shasum -a 256 "$work/events.json" | cut -d " " -f 1)
  grep -Fxq "Bundle SHA256 $hash" "$(dirname "$1")/report.txt" || { echo "Preview this bundle before applying" >&2; exit 1; }
  grep -q '"applied": false' "$(dirname "$1")/report.txt" || exit 1
fi
remote=$(ssh "${opts[@]}" "$host" 'umask 077; mktemp -d /tmp/ammy-merge.XXXXXXXX')
[[ "$remote" =~ ^/tmp/ammy-merge\.[A-Za-z0-9]+$ ]] || exit 1
trap 'ssh "${opts[@]}" "$host" "cd $remote && rm -f merge-ammy.py events.json && rmdir $remote"' EXIT
scp "${opts[@]}" scripts/merge-ammy.py "$work/events.json" "$host:$remote/"
flag=
if [[ $mode == apply ]]; then flag=--apply; fi
ssh "${opts[@]}" "$host" "umask 077; cd $remote && python3 merge-ammy.py merge $db events.json $flag" | tee "$work/report.txt"
