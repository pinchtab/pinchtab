package actions

import "testing"

func TestReplacedStateNotice(t *testing.T) {
	for _, tc := range []struct {
		result map[string]any
		want   string
	}{
		{map[string]any{"name": "login", "replaced": false}, ""},
		{map[string]any{"name": "login", "replaced": true}, `Replaced existing state "login"`},
		{map[string]any{"name": "login", "replaced": true, "previousSavedAt": "2026-09-26T07:00:00Z"}, `Replaced existing state "login" (previously saved at 2026-09-26T07:00:00Z)`},
	} {
		if got := replacedStateNotice(tc.result); got != tc.want {
			t.Errorf("replacedStateNotice(%v) = %q, want %q", tc.result, got, tc.want)
		}
	}
}
