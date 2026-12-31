#!/bin/bash
# navigate-refused-basic.sh — a navigation whose page load fails at the network
# level answers 502 page_load_failed with the bare net error, on a new tab and on an existing one,
# and a failed new tab is not left behind on the browser error page.

GROUP_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "${GROUP_DIR}/../../helpers/api.sh"

REFUSED_URL="http://127.0.0.1:65431/x"

assert_refused() {
  local label="$1"
  assert_http_status 502 "$label"
  assert_contains "$(echo "$RESULT" | jq -r '.error')" "net::ERR_CONNECTION_REFUSED" "$label names the net error"
  assert_result_eq '.code' "page_load_failed" "$label answers code page_load_failed"
  assert_result_eq '.details.netError' "ERR_CONNECTION_REFUSED" "$label carries the bare net error"
}

# ─────────────────────────────────────────────────────────────────
start_test "navigate: a refused port on a new tab fails and leaves no error-page tab"

BEFORE=$(get_tab_count)
pt_post /navigate -d "{\"url\":\"${REFUSED_URL}\",\"newTab\":true}"
assert_refused "new-tab navigate to a refused port"
AFTER=$(get_tab_count)
if [ "$AFTER" = "$BEFORE" ]; then
  pass_assert "the failed new tab was closed ($AFTER tabs)"
else
  fail_assert "tab count went from $BEFORE to $AFTER after a failed new-tab navigate"
fi
pt_get /tabs
if echo "$RESULT" | jq -e '[.tabs[].url] | any(startswith("chrome-error://"))' >/dev/null; then
  fail_assert "a chrome-error tab is listed after the failed navigate"
else
  pass_assert "no chrome-error tab is listed"
fi

end_test

# ─────────────────────────────────────────────────────────────────
start_test "navigate: a refused port on an existing tab fails with the net code"

pt_post /navigate -d "{\"url\":\"${FIXTURES_URL}/index.html\"}"
assert_ok "navigate to index.html"
TAB_ID=$(get_tab_id)
pt_post /navigate -d "{\"url\":\"${REFUSED_URL}\",\"tabId\":\"${TAB_ID}\"}"
assert_refused "existing-tab navigate to a refused port"

end_test
