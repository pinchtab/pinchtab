#!/bin/bash
# page-ends-offline-basic.sh — scroll jumps to the page ends, offline blocks real
# traffic and survives a navigation attempt, and a read verb answers an element
# state with the same reply as the action path.

GROUP_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "${GROUP_DIR}/../../helpers/api.sh"

assert_value_eq() {
  if [ "$1" = "$2" ]; then
    pass_assert "$3"
  else
    fail_assert "$3 (got '$1', expected '$2')"
  fi
}

eval_in_tab() {
  pinchtab POST /evaluate -d "$(jq -n --arg e "$1" --arg t "$2" '{expression:$e, tabId:$t, awaitPromise:true}')" >/dev/null
  echo "$RESULT" | jq -r '.result'
}

# ─────────────────────────────────────────────────────────────────
start_test "scroll: scrollTo bottom and top jump to the page ends"

pt_post /navigate -d "{\"url\":\"${FIXTURES_URL}/tall.html\",\"newTab\":true}" >/dev/null
SCROLL_TAB=$(get_tab_id)

pt_post /action -d "{\"kind\":\"scroll\",\"scrollTo\":\"bottom\",\"tabId\":\"${SCROLL_TAB}\"}" >/dev/null
assert_ok "scroll to bottom"
MAX_Y=$(eval_in_tab "document.scrollingElement.scrollHeight - window.innerHeight" "$SCROLL_TAB")
NOW_Y=$(eval_in_tab "window.scrollY" "$SCROLL_TAB")
if [ "${NOW_Y%.*}" -ge "$(( ${MAX_Y%.*} - 1 ))" ] && [ "${NOW_Y%.*}" -gt 1000 ]; then
  pass_assert "scrollY $NOW_Y reached the bottom ($MAX_Y)"
else
  fail_assert "scrollY $NOW_Y did not reach the bottom ($MAX_Y)"
fi

pt_post /action -d "{\"kind\":\"scroll\",\"scrollTo\":\"top\",\"tabId\":\"${SCROLL_TAB}\"}" >/dev/null
assert_ok "scroll to top"
assert_json_eq "$RESULT" '.result.scrollY // .scrollY' '0' "the reply reports scrollY 0"
assert_value_eq "$(eval_in_tab "window.scrollY" "$SCROLL_TAB")" "0" "the page is back at the top"

pt_post /action -d "{\"kind\":\"scroll\",\"scrollTo\":\"middle\",\"tabId\":\"${SCROLL_TAB}\"}" >/dev/null
assert_http_status 400 "an unknown page end is refused"

pt_post "/tabs/${SCROLL_TAB}/close" -d '{}' >/dev/null

end_test

# ─────────────────────────────────────────────────────────────────
start_test "offline: fetch and navigation are blocked, and the tab stays offline after a blocked navigation"

pt_post /navigate -d "{\"url\":\"${FIXTURES_URL}/index.html\",\"newTab\":true}" >/dev/null
OFF_TAB=$(get_tab_id)
FETCH_EXPR="(async () => { try { await fetch('/buttons.html', {cache:'no-store'}); return 'ok'; } catch (e) { return 'blocked'; } })()"

assert_value_eq "$(eval_in_tab "$FETCH_EXPR" "$OFF_TAB")" "ok" "control: fetch works online"

pt_post /emulation/offline -d "{\"offline\":true,\"tabId\":\"${OFF_TAB}\"}" >/dev/null
assert_ok "go offline"
assert_value_eq "$(eval_in_tab "$FETCH_EXPR" "$OFF_TAB")" "blocked" "fetch is blocked offline"
assert_value_eq "$(eval_in_tab "navigator.onLine" "$OFF_TAB")" "false" "navigator.onLine is false"

pt_post /navigate -d "{\"url\":\"${FIXTURES_URL}/buttons.html\",\"tabId\":\"${OFF_TAB}\"}" >/dev/null
assert_not_ok "top-level navigation is blocked offline"
assert_contains "$(echo "$RESULT" | jq -r '.error')" "INTERNET_DISCONNECTED" "navigation names the disconnect"
assert_value_eq "$(eval_in_tab "navigator.onLine" "$OFF_TAB")" "false" "the document the navigation left still reads offline"

pt_post /emulation/offline -d "{\"offline\":false,\"tabId\":\"${OFF_TAB}\"}" >/dev/null
assert_ok "go back online"
pt_post /navigate -d "{\"url\":\"${FIXTURES_URL}/buttons.html\",\"tabId\":\"${OFF_TAB}\"}" >/dev/null
assert_ok "navigation works again online"
assert_value_eq "$(eval_in_tab "$FETCH_EXPR" "$OFF_TAB")" "ok" "fetch works again online"
assert_value_eq "$(eval_in_tab "navigator.onLine" "$OFF_TAB")" "true" "navigator.onLine is true again"

pt_post "/tabs/${OFF_TAB}/close" -d '{}' >/dev/null

end_test

# ─────────────────────────────────────────────────────────────────
start_test "element state: a read verb and an action answer a hidden element with the same 422"

pt_post /navigate -d "{\"url\":\"${FIXTURES_URL}/form.html\",\"newTab\":true}" >/dev/null
STATE_TAB=$(get_tab_id)
eval_in_tab "document.getElementById('username').style.display='none'; 'hidden'" "$STATE_TAB" >/dev/null

pt_get "/box?selector=%23username&tabId=${STATE_TAB}" >/dev/null
READ_REPLY="$RESULT"
assert_http_status 422 "box on a hidden element answers 422"
pt_post /action -d "{\"kind\":\"click\",\"selector\":\"#username\",\"tabId\":\"${STATE_TAB}\"}" >/dev/null
ACTION_REPLY="$RESULT"
assert_http_status 422 "click on a hidden element answers 422"

assert_value_eq "$(echo "$READ_REPLY" | jq -r '.code')" "not_visible" "the read verb says not_visible"
assert_value_eq "$(echo "$READ_REPLY" | jq -r '.code')" "$(echo "$ACTION_REPLY" | jq -r '.code')" "read and action share the code"
assert_value_eq "$(echo "$READ_REPLY" | jq -r '.retryable')" "true" "the read verb marks not_visible retryable"
assert_value_eq "$(echo "$READ_REPLY" | jq -r '.retryable')" "$(echo "$ACTION_REPLY" | jq -r '.retryable')" "read and action share retryable"

pt_post "/tabs/${STATE_TAB}/close" -d '{}' >/dev/null

end_test
