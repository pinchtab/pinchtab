#!/usr/bin/env bash
# docker-profile-owner-smoke.sh — a second start never kills a running owner's Chrome.
#
# Builds pinchtab in Docker and, inside an Alpine + Chromium container, starts an
# owner bridge on the shared profile, then a second start against it:
#   1. same busy port, owner run from a renamed copy: the second bridge fails to bind
#   2. same, the second start is `pinchtab server`
#   3. owner run through a symlink, second bridge on a free port: profile in use
# Each case passes only when the owner's Chrome is still running afterwards.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="$(mktemp -d)"
trap 'rm -rf "${OUT:?}"' EXIT

docker run --rm -v "$ROOT":/src -v "$OUT":/out -w /src golang:1.26-alpine \
  go build -o /out/pinchtab ./cmd/pinchtab

cat > "$OUT/run.sh" <<'IN'
#!/bin/sh
set -u
mkdir -p /tmp/bin
cp /out/pinchtab /tmp/bin/pinchtab
cp /out/pinchtab /tmp/bin/pt-copy
ln -sf /tmp/bin/pinchtab /tmp/bin/pt-link
S=/tmp/state
mkdir -p "$S"
echo '{"server":{"port":"9867","token":"t","stateDir":"/tmp/state","bind":"127.0.0.1"}}' > /tmp/cfg.json
export PINCHTAB_CONFIG=/tmp/cfg.json
chromes() { pgrep -f "chrom.*$S" | wc -l; }
FAILED=0

check() {
  label=$1 owner=$2 expect=$3
  shift 3
  "$owner" bridge > /tmp/owner.log 2>&1 &
  OWNER=$!
  sleep 3
  curl -s -m 30 -H 'Authorization: Bearer t' -X POST http://127.0.0.1:9867/navigate -d '{"url":"about:blank"}' >/dev/null
  before=$(chromes)
  timeout 20 "$@" > /tmp/second.log 2>&1
  sleep 1
  after=$(chromes)
  if [ "$before" -gt 0 ] && [ "$after" -gt 0 ] && grep -q "$expect" /tmp/second.log; then
    echo "ok   $label (chrome $before -> $after)"
  else
    echo "FAIL $label (chrome $before -> $after): $(grep -iE 'killed|cannot|in use' /tmp/second.log | head -2)"
    FAILED=1
  fi
  kill "$OWNER" 2>/dev/null
  sleep 2
  pkill -f "chrom.*$S"
  sleep 1
}

check "busy port, renamed owner, second bridge" /tmp/bin/pt-copy "cannot listen" /tmp/bin/pinchtab bridge
check "busy port, renamed owner, second server" /tmp/bin/pt-copy "cannot listen" /tmp/bin/pinchtab server
check "symlinked owner, second bridge on a free port" /tmp/bin/pt-link "profile in use" /tmp/bin/pinchtab bridge --port 9900
exit $FAILED
IN

docker run --rm -v "$OUT":/out alpine:3.23 sh -c '
  apk add -q chromium curl >/dev/null
  adduser -D -h /home/u u >/dev/null
  su u -c "sh /out/run.sh"
'
echo "Profile owner smoke test passed."
