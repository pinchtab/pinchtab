#!/bin/bash

GROUP_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "${GROUP_DIR}/../../helpers/api.sh"

start_test "wait fn: a fn that does not parse is refused on the first poll"

pt_post /navigate -d "{\"url\":\"${FIXTURES_URL}/form.html\"}"
assert_ok "navigate to form fixture"

pt_post /wait -d '{"fn":"1 +","timeout":3000}'
assert_http_status 400 "unparseable fn"
assert_json_eq "$RESULT" '.code' 'invalid_fn' "code is invalid_fn"
assert_json_contains "$RESULT" '.error' 'SyntaxError' "error carries the SyntaxError"

end_test

start_test "wait fn: a throw is reported on timeout only while it keeps throwing"

pt_post /navigate -d "{\"url\":\"${FIXTURES_URL}/form.html\"}"
assert_ok "navigate to form fixture"

pt_post /wait -d '{"fn":"null.x","timeout":800}'
assert_ok "steady throw"
assert_json_eq "$RESULT" '.waited' 'false' "steady throw times out"
assert_json_contains "$RESULT" '.lastError' 'TypeError' "timeout carries the last thrown error"

pt_post /evaluate -d '{"expression":"window.__c=0"}'
pt_post /wait -d '{"fn":"(window.__c=(window.__c||0)+1) < 3 ? null.x : false","timeout":1500}'
assert_ok "throw then falsy"
assert_json_eq "$RESULT" '.waited' 'false' "throw then falsy times out"
assert_json_eq "$RESULT" '.lastError' 'null' "a throw that stopped is not reported"

pt_post /wait -d '{"fn":"false","timeout":800}'
assert_ok "falsy"
assert_json_eq "$RESULT" '.waited' 'false' "falsy times out"
assert_json_eq "$RESULT" '.lastError' 'null' "falsy carries no lastError"

pt_post /evaluate -d '{"expression":"setTimeout(()=>{window.__ready=true},400); 1"}'
pt_post /wait -d '{"fn":"window.__ready.ok || window.__ready","timeout":3000}'
assert_ok "throw then truthy"
assert_json_eq "$RESULT" '.waited' 'true' "a fn that throws while the page loads still succeeds"

end_test
