package textmatch

import "testing"

func TestEditDistance(t *testing.T) {
	cases := []struct {
		name string
		a, b string
		want int
	}{
		{"identical", "selector", "selector", 0},
		{"empty vs non-empty", "", "ref", 3},
		{"non-empty vs empty", "ref", "", 3},
		{"single insert", "scrol", "scroll", 1},
		{"single delete", "scroll", "scrol", 1},
		{"single substitute", "selectir", "selector", 1},
		{"transposition costs 2", "slector", "lsector", 2},
		{"not the prefix diff", "kitten", "sitting", 3},
		{"suffix shift", "abcdef", "bcdefg", 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := EditDistance(tc.a, tc.b); got != tc.want {
				t.Fatalf("EditDistance(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
			}
			if got := EditDistance(tc.b, tc.a); got != tc.want {
				t.Fatalf("EditDistance(%q, %q) = %d, want %d (symmetry)", tc.b, tc.a, got, tc.want)
			}
		})
	}
}
