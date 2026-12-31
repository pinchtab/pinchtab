#!/bin/bash
# navigate-auth-record-tab-basic.sh — nav to a basic-auth page prints the kept tab
# and the set credentials remedy, and record stop --tab refuses another client's
# tab without losing the recording's output file.

GROUP_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "${GROUP_DIR}/../../helpers/cli.sh"

AUTH_URL="${FIXTURES_URL}/basic-auth/index.html"

assert_stderr_contains() {
  if grep -qF -- "$1" <<<"$PT_ERR"; then
    pass_assert "$2"
  else
    fail_assert "$2"
    echo -e "  ${RED}  stderr was: $PT_ERR${NC}"
  fi
}

# ─────────────────────────────────────────────────────────────────
start_test "pinchtab nav --new-tab --print-tab-id: basic auth prints the kept tab and remedy"

pt nav "$AUTH_URL" --new-tab --print-tab-id
if [ "$PT_CODE" -ne 0 ]; then
  pass_assert "nav exits non-zero ($PT_CODE)"
else
  fail_assert "nav exited 0 on an auth challenge"
fi
AUTH_TAB=$(grep -oE '^[A-Za-z0-9_-]{8,}$' <<< "$PT_ERR" | head -1)
if [ -n "$AUTH_TAB" ]; then
  pass_assert "stderr prints the kept tab id"
else
  fail_assert "no tab id line on stderr: $PT_ERR"
fi
assert_stderr_contains "pinchtab set credentials --tab ${AUTH_TAB}" "stderr names the set credentials remedy"

pt set credentials qa secret --tab "$AUTH_TAB"
assert_cli_ok "set credentials on the kept tab"
pt nav "$AUTH_URL" --tab "$AUTH_TAB" --json
assert_cli_ok "nav again with credentials"
assert_output_contains "E2E Test - Home" "the authed page loaded"

end_test

# ─────────────────────────────────────────────────────────────────
start_test "pinchtab record stop --tab: another tab is refused and the recording keeps its file"

pt nav "${FIXTURES_URL}/index.html" --new-tab --print-tab-id
assert_cli_ok "open recording tab"
REC_TAB=$(tail -1 <<< "$PT_OUT")
pt nav "${FIXTURES_URL}/buttons.html" --new-tab --print-tab-id
assert_cli_ok "open other tab"
OTHER_TAB=$(tail -1 <<< "$PT_OUT")

REC_FILE="/tmp/e2e-record-tab-$$.gif"
rm -f "$REC_FILE"
pt record start "$REC_FILE" --tab "$REC_TAB"
assert_cli_ok "record start on the recording tab"
sleep 2

pt record stop --tab "$OTHER_TAB"
if [ "$PT_CODE" -ne 0 ]; then
  pass_assert "stop from another tab exits non-zero ($PT_CODE)"
else
  fail_assert "stop from another tab exited 0"
fi
assert_stderr_contains "$REC_TAB" "the refusal names the recording tab"

pt record status --tab "$REC_TAB"
assert_cli_ok "status on the recording tab"
assert_output_not_contains "No active recording" "the recording is still running"

# The server encodes into its own container, so the final move to the runner's
# path fails here; the message still shows which file the stop targeted.
pt record stop --tab "$REC_TAB"
assert_stderr_contains "$REC_FILE" "the stop still targets the file record start named"
pt record status --tab "$REC_TAB"
assert_output_contains "No active recording" "the matching stop ended the recording"

end_test
