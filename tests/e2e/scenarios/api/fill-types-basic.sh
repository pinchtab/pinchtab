#!/bin/bash
# fill-types-basic.sh — fill writes text-like inputs, textarea and contenteditable,
# and refuses every other element as 422 not_fillable without touching its value.

GROUP_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "${GROUP_DIR}/../../helpers/api.sh"

fill_selector() {
  pt_post /action -d "{\"kind\":\"fill\",\"selector\":\"$1\",\"text\":\"$2\",\"tabId\":\"${FILL_TAB}\"}"
}

value_of() {
  pt_get "/value?ref=$(printf '%s' "$1" | sed 's/#/%23/')&tabId=${FILL_TAB}"  >/dev/null
  echo "$RESULT" | jq -r '.value'
}

pt_post /navigate -d "{\"url\":\"${FIXTURES_URL}/fill-types.html\",\"newTab\":true}"
FILL_TAB=$(get_tab_id)

# ─────────────────────────────────────────────────────────────────
start_test "fill: text-like inputs, textarea and contenteditable accept text"

for pair in "#t-text:hello" "#t-untyped:hello" "#t-unknown:hello" "#t-email:a@b.co" "#t-number:42" "#t-date:2026-09-26" "#t-password:s3cret" "#t-area:hello"; do
  sel="${pair%%:*}"
  val="${pair#*:}"
  fill_selector "$sel" "$val"
  assert_ok "fill $sel"
  got=$(value_of "$sel")
  if [ "$got" = "$val" ]; then
    pass_assert "$sel holds $val"
  else
    fail_assert "$sel holds '$got', expected '$val'"
  fi
done

fill_selector "#t-editable" "rich"
assert_ok "fill contenteditable"
pt_get "/text?selector=%23t-editable&tabId=${FILL_TAB}"
assert_contains "$RESULT" "rich" "contenteditable holds the text"

end_test

# ─────────────────────────────────────────────────────────────────
start_test "fill: checkbox, radio, range, color, submit and button answer 422 not_fillable"

for pair in "#n-checkbox:on" "#n-radio:a" "#n-range:50" "#n-color:#000000" "#n-submit:Go" "#n-button:keep"; do
  sel="${pair%%:*}"
  before="${pair#*:}"
  fill_selector "$sel" "overwritten"
  assert_http_status 422 "fill $sel is refused"
  assert_json_eq "$RESULT" ".code" "not_fillable" "$sel answers not_fillable"
  got=$(value_of "$sel")
  if [ "$got" = "$before" ]; then
    pass_assert "$sel value stays $before"
  else
    fail_assert "$sel value became '$got', expected '$before'"
  fi
done

fill_selector "#n-checkbox" "x"
assert_contains "$(echo "$RESULT" | jq -r '.error')" "check or uncheck" "checkbox refusal points to check/uncheck"
fill_selector "#n-radio" "x"
assert_contains "$(echo "$RESULT" | jq -r '.error')" "check or uncheck" "radio refusal points to check/uncheck"
pt_get "/checked?ref=%23n-checkbox&tabId=${FILL_TAB}"
assert_json_eq "$RESULT" ".checked" "false" "the refused fill did not tick the checkbox"

pt_post "/tabs/${FILL_TAB}/close" -d '{}'

end_test
