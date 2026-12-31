#!/bin/bash
# navigate-status-basic.sh — /navigate reports the HTTP status the document loaded with.

GROUP_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "${GROUP_DIR}/../../helpers/api.sh"

# ─────────────────────────────────────────────────────────────────
start_test "navigate to a missing page succeeds and reports status 404"

pt_post /navigate -d "{\"url\":\"${FIXTURES_URL}/missing-page-for-status.html\"}"
assert_ok "a 404 page still loads"
assert_json_eq "$RESULT" '.status' '404'
assert_json_exists "$RESULT" '.tabId'

end_test

# ─────────────────────────────────────────────────────────────────
start_test "navigate to a good page reports status 200"

pt_post /navigate -d "{\"url\":\"${FIXTURES_URL}/\"}"
assert_json_eq "$RESULT" '.status' '200'
assert_json_contains "$RESULT" '.title' 'E2E Test'

end_test

# ─────────────────────────────────────────────────────────────────
start_test "navigate --new-tab to a missing page reports status 404"

pt_post /navigate -d "{\"url\":\"${FIXTURES_URL}/missing-page-for-status.html\",\"newTab\":true}"
assert_ok "a 404 page still loads in a new tab"
assert_json_eq "$RESULT" '.status' '404'

end_test
