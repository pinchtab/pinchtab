#!/bin/bash
# clipboard-basic.sh — CLI clipboard commands.

GROUP_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "${GROUP_DIR}/../../helpers/cli.sh"

# ─────────────────────────────────────────────────────────────────
start_test "pinchtab clipboard write <text>"

UNIQUE_TEXT="pinchtab-cli-$(date +%s)"
pt_ok clipboard write "$UNIQUE_TEXT"
assert_output_contains "updated\|Clipboard" "confirms update"

end_test

# ─────────────────────────────────────────────────────────────────
start_test "pinchtab clipboard read"

pt_ok clipboard read
assert_output_contains "$UNIQUE_TEXT" "reads back written text"

end_test

# ─────────────────────────────────────────────────────────────────
start_test "pinchtab clipboard copy <text>"

COPY_TEXT="pinchtab-copy-$(date +%s)"
pt_ok clipboard copy "$COPY_TEXT"
assert_output_contains "updated\|Clipboard" "confirms copy"

end_test

# ─────────────────────────────────────────────────────────────────
start_test "pinchtab clipboard paste"

pt nav "${FIXTURES_URL}/clipboard-paste.html" --new-tab --print-tab-id
assert_cli_ok "open paste fixture"
PASTE_TAB=$(tail -1 <<< "$PT_OUT")

pt clipboard paste --tab "$PASTE_TAB"
assert_exit_code 1 "paste with nothing focused fails"
if grep -qF "Nothing is focused" <<< "$PT_ERR"; then
  pass_assert "stderr says nothing is focused"
else
  fail_assert "stderr says nothing is focused (was: $PT_ERR)"
fi

pt focus "#plain" --tab "$PASTE_TAB"
assert_cli_ok "focus the plain input"
pt_ok clipboard paste --tab "$PASTE_TAB"
assert_output_contains "into tab $PASTE_TAB" "paste reports the target tab"
pt_ok clipboard read
assert_output_contains "$COPY_TEXT" "read still returns the stored text"
pt value "#plain" --tab "$PASTE_TAB"
assert_output_contains "$COPY_TEXT" "the focused input received the text"

end_test

# ─────────────────────────────────────────────────────────────────
start_test "pinchtab clipboard help"

pt_ok clipboard --help
assert_output_contains "read\|write\|clipboard" "shows usage"

end_test
