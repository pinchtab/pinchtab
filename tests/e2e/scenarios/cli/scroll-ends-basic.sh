#!/bin/bash
# scroll-ends-basic.sh — pinchtab scroll top|bottom jumps to the page ends, and a
# bare word that is neither a keyword nor a matching selector keeps its 404 with
# a hint listing the keywords.

GROUP_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "${GROUP_DIR}/../../helpers/cli.sh"

# ─────────────────────────────────────────────────────────────────
start_test "pinchtab scroll bottom and top jump to the page ends"

pt nav "${FIXTURES_URL}/tall.html" --new-tab --print-tab-id
assert_cli_ok "open tall page"
SCROLL_TAB=$(tail -1 <<< "$PT_OUT")

pt_ok scroll bottom --tab "$SCROLL_TAB"
pt eval "window.scrollY > 1000" --tab "$SCROLL_TAB"
assert_output_contains "true" "scroll bottom left the page near its end"
pt_ok scroll top --tab "$SCROLL_TAB"
pt eval "window.scrollY" --tab "$SCROLL_TAB"
assert_output_contains "^0$" "scroll top returned to scrollY 0"

pt scroll sideways --tab "$SCROLL_TAB"
assert_exit_code 3 "a bare word that matches no element exits 3"
for keyword in up down left right top bottom; do
  if grep -qw -- "$keyword" <<< "$PT_ERR"; then
    pass_assert "the hint lists $keyword"
  else
    fail_assert "the hint lists $keyword (stderr: $PT_ERR)"
  fi
done

end_test
