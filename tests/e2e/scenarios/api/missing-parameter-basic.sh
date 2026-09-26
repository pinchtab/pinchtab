#!/bin/bash
# missing-parameter-basic.sh — every endpoint answers a missing required query
# parameter or body field with one shape: 400 missing_parameter, "<name> is
# required", details.parameter naming the field.

GROUP_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "${GROUP_DIR}/../../helpers/api.sh"

probe_missing() {
  local method="$1" path="$2" body="$3" parameter="$4"
  if [ -n "$body" ]; then
    pinchtab "$method" "$path" -d "$body"
  else
    pinchtab "$method" "$path"
  fi
  assert_http_status 400 "$method $path answers 400"
  assert_json_eq "$RESULT" '.code' 'missing_parameter' "$method $path answers missing_parameter"
  assert_json_eq "$RESULT" '.details.parameter' "$parameter" "$method $path names $parameter in details"
  assert_contains "$(echo "$RESULT" | jq -r '.error')" "$parameter" "$method $path names $parameter in the message"
  assert_contains "$(echo "$RESULT" | jq -r '.error')" "is required" "$method $path says it is required"
}

pt_post /navigate -d "{\"url\":\"${FIXTURES_URL}/form.html\"}" >/dev/null

# ─────────────────────────────────────────────────────────────────
start_test "missing query parameters answer 400 missing_parameter"

probe_missing GET "/attr" "" "selector"
probe_missing GET "/attr?selector=%23username" "" "name"
probe_missing GET "/attr?ref=%23username" "" "name"
probe_missing GET "/count" "" "selector"
probe_missing GET "/box" "" "selector"
probe_missing GET "/visible" "" "selector"
probe_missing GET "/state/show" "" "name"
probe_missing DELETE "/state" "" "name"

end_test

# ─────────────────────────────────────────────────────────────────
start_test "missing body fields answer 400 missing_parameter"

probe_missing POST "/action" '{}' "kind"
probe_missing POST "/wait" '{}' "selector"
probe_missing POST "/find" '{}' "query"
probe_missing POST "/extract" '{}' "schema"
probe_missing POST "/emulation/credentials" '{}' "username"
probe_missing POST "/emulation/media" '{}' "feature"
probe_missing POST "/emulation/headers" '{}' "headers"
probe_missing POST "/frame" '{}' "target"
probe_missing POST "/storage" '{}' "key"
probe_missing POST "/storage" '{"key":"k","value":"v"}' "type"
probe_missing POST "/state/load" '{}' "name"

end_test

# ─────────────────────────────────────────────────────────────────
start_test "ref is accepted as the selector alias on attr, count and the element inspections"

pt_get "/attr?ref=%23username&name=type" >/dev/null
assert_ok "attr by ref"
assert_json_eq "$RESULT" '.value' 'text' "attr by ref reads the attribute"
pt_get "/count?ref=%23username" >/dev/null
assert_ok "count by ref"
assert_json_eq "$RESULT" '.count' '1' "count by ref counts one element"
pt_get "/box?ref=%23username" >/dev/null
assert_ok "box by ref"
assert_json_exists "$RESULT" '.box.width' "box by ref measures the element"
probe_missing GET "/attr?name=type" "" "selector"
assert_contains "$(echo "$RESULT" | jq -r '.error')" "(or ref)" "the message names ref as the alias"

pt_get "/snapshot?filter=interactive" >/dev/null
USER_REF=$(echo "$RESULT" | jq -r '[.nodes[] | select(.role == "textbox") | .ref] | first // empty')
pt_get "/styles?ref=${USER_REF}" >/dev/null
assert_ok "styles by snapshot ref"
pt_get "/html?ref=${USER_REF}" >/dev/null
assert_ok "html by snapshot ref"
assert_contains "$RESULT" "username" "html by snapshot ref returns the element"

end_test
