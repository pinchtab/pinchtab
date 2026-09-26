#!/bin/bash
# server-prune-wait-state-extended.sh — server list --prune removes only dead or
# reused pid records, never signals, keeps an unverifiable live one; wait refuses
# an unknown --state.

GROUP_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "${GROUP_DIR}/../../helpers/cli.sh"

PRUNE_DIR=$(mktemp -d /tmp/pt-prune-XXXXXX)
PRUNE_CONFIG="${PRUNE_DIR}/config.json"
printf '{"server":{"token":"prune-token","stateDir":"%s"}}\n' "$PRUNE_DIR" > "$PRUNE_CONFIG"

sleep 300 &
REUSED_PID=$!
sleep 300 &
BARE_PID=$!

scenario_cleanup() {
  kill "$REUSED_PID" "$BARE_PID" 2>/dev/null || true
}

plant_records() {
  printf '{"pid":999999,"executable":"/usr/local/bin/pinchtab","marker":"m-dead","url":"http://127.0.0.1:9871"}\n' > "${PRUNE_DIR}/server-9871.pid"
  printf '{"pid":%d,"executable":"/usr/local/bin/pinchtab","marker":"m-reused","url":"http://127.0.0.1:9872"}\n' "$REUSED_PID" > "${PRUNE_DIR}/server-9872.pid"
  printf '%d\n' "$BARE_PID" > "${PRUNE_DIR}/server-9873.pid"
}

server_list() {
  set +e
  PT_OUT=$(env PINCHTAB_CONFIG="$PRUNE_CONFIG" pinchtab server list "$@" 2>/tmp/pt-prune-err)
  PT_CODE=$?
  set -e
  PT_ERR=$(cat /tmp/pt-prune-err)
  echo "$PT_OUT" | head -5
}

# ─────────────────────────────────────────────────────────────────
start_test "pinchtab server list without --prune reports stale records and removes none"

plant_records
server_list --json
assert_exit_code 0 "server list exits 0"
assert_output_jq '[.[] | select(.pruned == true)] | length == 0' "nothing is marked pruned" "nothing is marked pruned"
assert_output_jq 'length == 3' "all three planted records are listed" "all three planted records are listed"
for port in 9871 9872 9873; do
  assert_file_exists "${PRUNE_DIR}/server-${port}.pid" "server-${port}.pid is kept"
done

end_test

# ─────────────────────────────────────────────────────────────────
start_test "pinchtab server list --prune removes dead and reused records and keeps the unverifiable live one"

server_list --prune
assert_exit_code 0 "server list --prune exits 0"
assert_output_contains "pruned=true" "pruned rows print pruned=true"
if [ ! -e "${PRUNE_DIR}/server-9871.pid" ] && [ ! -e "${PRUNE_DIR}/server-9872.pid" ]; then
  pass_assert "the dead and reused records were removed"
else
  fail_assert "a dead or reused record survived: $(ls "$PRUNE_DIR")"
fi
assert_file_exists "${PRUNE_DIR}/server-9873.pid" "the live record without metadata is kept"
if kill -0 "$REUSED_PID" 2>/dev/null && kill -0 "$BARE_PID" 2>/dev/null; then
  pass_assert "no process was signalled"
else
  fail_assert "prune killed a process it only had a record for"
fi

plant_records
server_list --prune --json
assert_output_jq "([.[] | select(.pruned == true) | .pid] | sort) == ([${REUSED_PID},999999] | sort)" "json marks exactly the dead and reused records pruned" "json marks exactly the dead and reused records pruned"

end_test

# ─────────────────────────────────────────────────────────────────
start_test "pinchtab wait --state with an unknown value exits non-zero naming the supported states"

pt nav "${FIXTURES_URL}/form.html"
assert_cli_ok "open form"
pt wait "#username" --state hiden --timeout-ms 1000
if [ "$PT_CODE" -ne 0 ] && grep -q "hidden" <<< "$PT_ERR"; then
  pass_assert "wait --state hiden exits $PT_CODE naming hidden"
else
  fail_assert "wait --state hiden exited $PT_CODE with stderr: $PT_ERR"
fi
pt_ok wait "#username" --state visible --timeout-ms 3000

end_test
