#!/bin/bash
# box-wait-state-basic.sh — box answers a hidden element 422 not_visible with a
# wait hint and an unknown selector 404, and wait refuses an unknown state 400.

GROUP_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "${GROUP_DIR}/../../helpers/api.sh"

pt_post /navigate -d "{\"url\":\"${FIXTURES_URL}/form.html\",\"newTab\":true}" >/dev/null
BOX_TAB=$(get_tab_id)

# ─────────────────────────────────────────────────────────────────
start_test "box: rendered 200, hidden 422 not_visible with a wait hint, unknown 404"

pt_get "/box?selector=%23username&tabId=${BOX_TAB}" >/dev/null
assert_ok "box on a rendered element"
assert_json_exists "$RESULT" '.box.width' "the rendered box has a width"

pt_get "/box?selector=%23no-such-element&tabId=${BOX_TAB}" >/dev/null
assert_http_status 404 "box on an unknown selector stays 404"
assert_json_eq "$RESULT" '.code' 'element_not_found' "unknown selector answers element_not_found"

pt_post /evaluate -d "{\"expression\":\"document.getElementById('username').style.display='none'; 1\",\"tabId\":\"${BOX_TAB}\"}" >/dev/null
pt_get "/box?selector=%23username&tabId=${BOX_TAB}" >/dev/null
assert_http_status 422 "box on a display:none element answers 422"
assert_json_eq "$RESULT" '.code' 'not_visible' "hidden element answers not_visible"
assert_contains "$(echo "$RESULT" | jq -r '.error, (.details // {} | tostring)')" "wait" "the reply hints at waiting for the element"

end_test

# ─────────────────────────────────────────────────────────────────
start_test "wait: an unknown state is refused 400 naming visible and hidden"

pt_post /wait -d "{\"selector\":\"#username\",\"state\":\"hiden\",\"timeout\":1000,\"tabId\":\"${BOX_TAB}\"}" >/dev/null
assert_http_status 400 "state hiden is refused"
assert_contains "$(echo "$RESULT" | jq -r '.error')" "visible" "the refusal names visible"
assert_contains "$(echo "$RESULT" | jq -r '.error')" "hidden" "the refusal names hidden"

pt_post /wait -d "{\"selector\":\"#username\",\"state\":\"hidden\",\"timeout\":3000,\"tabId\":\"${BOX_TAB}\"}" >/dev/null
assert_ok "state hidden on the hidden element is accepted and met"
pt_post /wait -d "{\"selector\":\"#password\",\"state\":\"visible\",\"timeout\":3000,\"tabId\":\"${BOX_TAB}\"}" >/dev/null
assert_ok "state visible on a visible element is accepted and met"

pt_post "/tabs/${BOX_TAB}/close" -d '{}' >/dev/null

end_test
