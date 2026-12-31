#!/bin/bash
# navigate-auth-basic.sh — a page behind HTTP Basic auth answers 502 auth_required
# with a set credentials remedy, keeps the new tab, and loads once credentials are
# set on that tab. The existing-tab case runs first: Chrome caches credentials per
# origin, so it must see the challenge before any tab authenticates.

GROUP_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "${GROUP_DIR}/../../helpers/api.sh"

AUTH_URL="${FIXTURES_URL}/basic-auth/index.html"

# ─────────────────────────────────────────────────────────────────
start_test "navigate: a basic-auth page on an existing tab answers auth_required naming it"

pt_post /navigate -d "{\"url\":\"${FIXTURES_URL}/index.html\",\"newTab\":true}"
assert_ok "open a tab"
TAB_ID=$(get_tab_id)
pt_post /navigate -d "{\"url\":\"${AUTH_URL}\",\"tabId\":\"${TAB_ID}\"}"
assert_http_status 502 "existing-tab auth challenge stays 502"
assert_json_eq "$RESULT" ".code" "auth_required" "existing-tab auth challenge answers auth_required"
assert_json_eq "$RESULT" ".details.tabId" "$TAB_ID" "reply names the existing tab"

pt_post "/tabs/${TAB_ID}/close" -d '{}'

end_test

# ─────────────────────────────────────────────────────────────────
start_test "navigate: a basic-auth page on a new tab answers auth_required and keeps the tab"

BEFORE=$(get_tab_count)
pt_post /navigate -d "{\"url\":\"${AUTH_URL}\",\"newTab\":true}"
assert_http_status 502 "auth challenge stays 502, not 401"
assert_json_eq "$RESULT" ".code" "auth_required" "auth failure has its own code"
assert_contains "$(echo "$RESULT" | jq -r '.error')" "ERR_INVALID_AUTH_CREDENTIALS" "error names the net error"
AUTH_TAB=$(echo "$RESULT" | jq -r '.details.tabId // empty')
if [ -n "$AUTH_TAB" ]; then
  pass_assert "reply carries the kept tab id"
else
  fail_assert "reply has no details.tabId: $RESULT"
fi
assert_contains "$RESULT" "pinchtab set credentials --tab ${AUTH_TAB}" "remedy names set credentials on the kept tab"
AFTER=$(get_tab_count)
if [ "$AFTER" = "$((BEFORE + 1))" ]; then
  pass_assert "the new tab was kept ($AFTER tabs)"
else
  fail_assert "tab count went from $BEFORE to $AFTER after an auth-refused new-tab navigate"
fi

pt_post "/tabs/${AUTH_TAB}/emulation/credentials" -d '{"username":"qa","password":"secret"}'
assert_ok "set credentials on the kept tab"
pt_post /navigate -d "{\"url\":\"${AUTH_URL}\",\"tabId\":\"${AUTH_TAB}\"}"
assert_ok "navigate again with credentials"
assert_json_eq "$RESULT" ".title" "E2E Test - Home" "the authed page loaded"

pt_post "/tabs/${AUTH_TAB}/close" -d '{}'

end_test
