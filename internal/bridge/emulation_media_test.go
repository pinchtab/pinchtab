package bridge

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pinchtab/pinchtab/internal/testbrowser"
)

func TestEmulatedMediaFeaturesAccumulatePerTab(t *testing.T) {
	profile := testbrowser.ProfileDir(t)
	alloc, cancelAlloc := chromedp.NewExecAllocator(context.Background(), append(
		chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(testbrowser.Path(t)),
		chromedp.UserDataDir(profile),
		chromedp.Flag("headless", true),
		chromedp.Flag("no-sandbox", true),
	)...)
	ctx, cancel := chromedp.NewContext(alloc)
	ctx, cancelTimeout := context.WithTimeout(ctx, 20*time.Second)
	t.Cleanup(func() {
		cancelTimeout()
		cancel()
		cancelAlloc()
		_ = os.RemoveAll(profile)
	})
	if err := chromedp.Run(ctx, chromedp.Navigate("about:blank")); err != nil {
		t.Fatal(err)
	}
	b := &Bridge{}
	matches := func(query string) bool {
		t.Helper()
		var ok bool
		if err := chromedp.Run(ctx, chromedp.Evaluate(`matchMedia("`+query+`").matches`, &ok)); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	scheme := "light"
	if matches("(prefers-color-scheme: light)") {
		scheme = "dark"
	}
	emulated, reduce := "(prefers-color-scheme: "+scheme+")", "(prefers-reduced-motion: reduce)"

	if err := b.SetEmulatedMedia(ctx, "prefers-color-scheme", scheme); err != nil {
		t.Fatal(err)
	}
	if err := b.SetEmulatedMedia(ctx, "prefers-reduced-motion", "reduce"); err != nil {
		t.Fatal(err)
	}
	if !matches(emulated) || !matches(reduce) {
		t.Fatalf("after setting both: scheme=%v reduce=%v, want both", matches(emulated), matches(reduce))
	}

	if err := b.SetEmulatedMedia(ctx, "prefers-reduced-motion", ""); err != nil {
		t.Fatal(err)
	}
	if !matches(emulated) || matches(reduce) {
		t.Fatalf("after clearing reduced motion: scheme=%v reduce=%v, want the scheme only", matches(emulated), matches(reduce))
	}

	if err := DisableAnimationsOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if !matches(emulated) || !matches(reduce) {
		t.Fatalf("after noAnimations: scheme=%v reduce=%v, want both", matches(emulated), matches(reduce))
	}
}

func TestValidateMediaFeatureNamesTheFeatureAndValue(t *testing.T) {
	for _, tc := range []struct{ feature, value string }{
		{"prefers-color-scheme", "purple"}, {"prefers-reduced-motoin", "reduce"},
	} {
		err := ValidateMediaFeature(tc.feature, tc.value)
		if err == nil || !strings.Contains(err.Error(), tc.feature) || !strings.Contains(err.Error(), tc.value) {
			t.Errorf("ValidateMediaFeature(%q, %q) = %v, want an error naming both", tc.feature, tc.value, err)
		}
	}
	for _, tc := range []struct{ feature, value string }{
		{"prefers-color-scheme", "dark"}, {"prefers-color-scheme", ""}, {"forced-colors", "active"},
	} {
		if err := ValidateMediaFeature(tc.feature, tc.value); err != nil {
			t.Errorf("ValidateMediaFeature(%q, %q) = %v, want nil", tc.feature, tc.value, err)
		}
	}
}
