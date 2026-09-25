#!/usr/bin/env bash
set -euo pipefail

IMAGE="${1:-pinchtab-local:test}"
SMOKE_TOKEN="pinchtab-smoke-token-${RANDOM}${RANDOM}"

NAME="pinchtab-smoke-${RANDOM}${RANDOM}"
FAILED=0

fail() {
  FAILED=1
  echo "$1"
  exit 1
}

cleanup() {
  if docker ps -a --format '{{.Names}}' | grep -Fxq "$NAME"; then
    if [ "$FAILED" -ne 0 ]; then
      echo ""
      echo "Container logs:"
      docker logs "$NAME" 2>&1 | tail -50 || true
    fi
    docker rm -f "$NAME" >/dev/null 2>&1 || true
  fi
}
trap 'rc=$?; [ "$rc" -ne 0 ] && FAILED=1; cleanup' EXIT

health_check() {
  docker exec "$NAME" sh -c \
    "wget -qO- --header='Authorization: Bearer $SMOKE_TOKEN' http://127.0.0.1:9867/health" \
    >/dev/null 2>&1
}

wait_healthy() {
  echo "Waiting for PinchTab to become healthy..."
  for _ in $(seq 1 60); do
    if health_check; then
      return 0
    fi
    sleep 1
  done
  fail "health check did not pass within 60s"
}

config_get() {
  docker exec "$NAME" pinchtab config get "$1" | tr -d '\r'
}

expect_config() {
  local actual
  actual="$(config_get "$1")"
  if [ "$actual" != "$2" ]; then
    fail "unexpected $1 $3: $actual (want $2)"
  fi
}

expect_token() {
  local actual
  actual="$(docker exec "$NAME" pinchtab config token --stdout | tr -d '\r')"
  if [ "$actual" != "$SMOKE_TOKEN" ]; then
    fail "unexpected server.token $1: $actual (want $SMOKE_TOKEN)"
  fi
}

# No host port mapping needed — all checks run via docker exec inside the container.
docker run -d --name "$NAME" -e PINCHTAB_TOKEN="$SMOKE_TOKEN" "$IMAGE" >/dev/null
wait_healthy

expect_config server.bind "0.0.0.0" "on a fresh volume"
expect_token "on a fresh volume"

config_path="$(docker exec "$NAME" pinchtab config path | tr -d '\r')"
if [ -z "$config_path" ]; then
  fail "failed to determine container config path"
fi

if ! docker exec "$NAME" test -f "$config_path"; then
  fail "config file not found at reported path: $config_path"
fi

docker exec "$NAME" pinchtab config set server.bind "127.0.0.1" >/dev/null
docker restart "$NAME" >/dev/null
wait_healthy

expect_config server.bind "127.0.0.1" "after restart"
expect_token "after restart"

FAILED=0
echo "Docker smoke test passed."
