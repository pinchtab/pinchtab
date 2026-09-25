package cfchallenge

import (
	"strings"
	"testing"
)

func TestIsChallengeTitle(t *testing.T) {
	cases := []struct {
		title string
		want  bool
	}{
		{"Just a moment...", true},
		{"JUST A MOMENT", true},
		{"Attention Required! | Cloudflare", true},
		{"Checking your browser before accessing", true},
		{"Example Domain", false},
		{"", false},
	}
	for _, c := range cases {
		if got := IsChallengeTitle(c.title); got != c.want {
			t.Errorf("IsChallengeTitle(%q) = %v, want %v", c.title, got, c.want)
		}
	}
}

func TestSharedDataNonEmpty(t *testing.T) {
	if len(TitleIndicators) == 0 || len(CTypeTokens) == 0 {
		t.Fatal("shared CF substrate slices must not be empty")
	}
	if TurnstileBoxJS == "" || EmbeddedTurnstileScriptJS == "" || SpinnerText == "" {
		t.Fatal("shared CF substrate strings must not be empty")
	}
}

func TestIsInterstitialKeysOnEachInterstitialMarker(t *testing.T) {
	for _, marker := range InterstitialMarkers {
		if !IsInterstitial("Un momento…", "<html><script>"+marker+"</script></html>") {
			t.Errorf("a localized page carrying %q was not recognised as an interstitial", marker)
		}
	}
	for _, html := range []string{
		`<script src="/cdn-cgi/challenge-platform/scripts/jsd/main.js"></script>`,
		`<script>window._cf_chl_opt={cType:'managed'};</script>`,
	} {
		want := strings.Contains(html, "_cf_chl_opt")
		if got := IsInterstitial("Example Store", html); got != want {
			t.Errorf("IsInterstitial(%q) = %v, want %v", html, got, want)
		}
	}
}
