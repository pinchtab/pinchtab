package solvers

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/pinchtab/pinchtab/internal/autosolver"
	"github.com/pinchtab/pinchtab/internal/srccensus"
)

func TestClickJitterStaysInsideItsWindow(t *testing.T) {
	limit := cfClickJitterPx / 2.0
	for i := 0; i < 1000; i++ {
		got := cfClickJitter()
		if math.Abs(got) > limit {
			t.Fatalf("cfClickJitter() = %v, outside ±%v: a click offset wider than the checkbox lands beside it", got, limit)
		}
	}
}

// A constant offset is not jitter: it clicks the same relative point every attempt,
// which is the fingerprint the jitter was ported to remove.
func TestClickJitterVaries(t *testing.T) {
	first := cfClickJitter()
	for i := 0; i < 1000; i++ {
		if cfClickJitter() != first {
			return
		}
	}
	t.Fatalf("cfClickJitter() returned %v on 1001 consecutive draws, so every attempt clicks the identical relative point", first)
}

// Solve runs inside HTTP handler goroutines and inside the auto-trigger's own
// goroutine, so two solves can draw at once. This test only FAILS under -race, which
// the standard unit run does not use — TestThisPackageDrawsRandomnessFromTheGlobalSource
// is the check that bites in a plain run, and this one is what a -race run reports.
func TestClickJitterIsSafeForConcurrentSolves(t *testing.T) {
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 500; j++ {
				_ = cfClickJitter()
			}
		}()
	}
	wg.Wait()
}

// math/rand's *Rand is not goroutine-safe; the top-level functions are. A private
// seeded generator in this package would therefore be raced by concurrent solves, and
// the race is invisible to the standard unit run because it carries no -race flag —
// so the property is pinned at the source instead of by the concurrent test above.
func TestThisPackageDrawsRandomnessFromTheGlobalSource(t *testing.T) {
	pkg := srccensus.Load(t, ".", 2)

	for _, site := range pkg.CallsAllowingNone("rand.New") {
		t.Errorf("%s constructs its own *rand.Rand; math/rand's *Rand is not goroutine-safe and a solver draws from several goroutines at once (an HTTP handler and the auto-trigger). Call the top-level rand functions, which are, and keep the #nosec note on the call", site)
	}
}

const germanInterstitial = `<!DOCTYPE html><html lang="de"><head><title>Einen Moment bitte…</title></head>
<body class="no-js">
<div class="main-wrapper" role="main">
  <h1>example.com</h1>
  <p id="challenge-running">Überprüfung, ob Sie ein Mensch sind. Dies kann einige Sekunden dauern.</p>
</div>
<script>window.__cf_chl_opt = {cvId: '3', cType: 'non-interactive', cRay: '8f1a2b3c4d5e6f70'};</script>
<script src="/cdn-cgi/challenge-platform/h/b/orchestrate/chl_page/v1?ray=8f1a2b3c4d5e6f70"></script>
</body></html>`

const englishInterstitial = `<!DOCTYPE html><html><head><title>Just a moment...</title></head>
<body class="no-js">
<div id="challenge-running">Checking your browser before accessing example.com.</div>
<script>window.__cf_chl_opt = {cvId: '3', cType: 'managed'};</script>
<script src="/cdn-cgi/challenge-platform/h/b/orchestrate/chl_page/v1?ray=8f1a2b3c4d5e6f70"></script>
</body></html>`

const embeddedTurnstilePage = `<!DOCTYPE html><html><head><title>Sign in</title>
<script src="https://challenges.cloudflare.com/turnstile/v0/api.js" async defer></script></head>
<body><form><input name="user"><div class="cf-turnstile" data-sitekey="1x00000000000000000000AA"></div><button>Sign in</button></form></body></html>`

type cfMockExecutor struct {
	jsMockExecutor
	html string
}

func (m *cfMockExecutor) Evaluate(_ context.Context, _ string, result interface{}) error {
	m.evals++
	if out, ok := result.(*string); ok {
		*out = m.html
	}
	return nil
}

func builtinSolvers() []autosolver.Solver {
	return []autosolver.Solver{&Cloudflare{}, &JSChallenge{}}
}

func claimants(t *testing.T, page autosolver.Page) []string {
	t.Helper()
	var names []string
	for _, s := range builtinSolvers() {
		ok, err := s.CanHandle(context.Background(), page)
		if err != nil {
			t.Fatalf("%s CanHandle error: %v", s.Name(), err)
		}
		if ok {
			names = append(names, s.Name())
		}
	}
	return names
}

// A localized interstitial carries the challenge-platform markers under a title
// in another language. Detection classifies it as turnstile, which JSChallenge
// refuses, so if the Cloudflare solver keeps judging by the English title the
// page is detected and then claimed by nobody.
func TestCloudflareClaimsALocalizedInterstitial(t *testing.T) {
	page := &jsMockPage{title: "Einen Moment bitte…", url: "https://example.com/", htmlSeq: []string{germanInterstitial}}
	got := claimants(t, page)
	if len(got) != 1 || got[0] != autosolver.CloudflareSolverName {
		t.Fatalf("claimed by %v, want only %s", got, autosolver.CloudflareSolverName)
	}
}

func TestCloudflareStillClaimsAnEnglishInterstitial(t *testing.T) {
	page := &jsMockPage{title: "Just a moment...", url: "https://example.com/", htmlSeq: []string{englishInterstitial}}
	got := claimants(t, page)
	if len(got) != 1 || got[0] != autosolver.CloudflareSolverName {
		t.Fatalf("claimed by %v, want only %s", got, autosolver.CloudflareSolverName)
	}
}

// A sign-in form with an embedded Turnstile widget is a page to fill in, not an
// interstitial to get past: the challenge platform is not running it.
func TestCloudflareLeavesAnEmbeddedTurnstileWidgetAlone(t *testing.T) {
	page := &jsMockPage{title: "Sign in", url: "https://example.com/login", htmlSeq: []string{embeddedTurnstilePage}}
	if got := claimants(t, page); len(got) != 0 {
		t.Fatalf("claimed by %v, want nobody", got)
	}
}

// Solve used to decide "still challenged" by the English title too, so a
// localized page was reported solved before anything was done to it.
func TestCloudflareSolveDoesNotCallALocalizedInterstitialSolved(t *testing.T) {
	page := &jsMockPage{title: "Einen Moment bitte…", url: "https://example.com/", htmlSeq: []string{germanInterstitial}}
	executor := &cfMockExecutor{html: germanInterstitial}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()

	result, _ := (&Cloudflare{}).Solve(ctx, page, executor)
	if result.Solved {
		t.Fatalf("reported solved while the interstitial markers were still on the page: %+v", result)
	}
}

const botManagementPage = `<!DOCTYPE html><html><head><title>Example Store</title></head>
<body><h1>Example Store</h1><a href="/cart">Cart</a>
<script>(function(){window.__CF$cv$params={r:'8f1a2b3c4d5e6f70',t:'MTcyNzI5NjAwMC4wMDAwMDA='};var a=document.createElement('script');a.src='/cdn-cgi/challenge-platform/scripts/jsd/main.js';document.getElementsByTagName('head')[0].appendChild(a);})();</script>
</body></html>`

// Bot Management injects its detection script from the challenge-platform path
// into ordinary pages, including the one a solved challenge lands on, so that
// path alone must neither claim a page nor keep a solved one "challenged".
func TestCloudflareIgnoresTheBotManagementScriptOnAnOrdinaryPage(t *testing.T) {
	page := &jsMockPage{title: "Example Store", url: "https://example.com/", htmlSeq: []string{botManagementPage}}
	if got := claimants(t, page); len(got) != 0 {
		t.Fatalf("claimed by %v, want nobody", got)
	}

	result, err := (&Cloudflare{}).Solve(context.Background(), page, &cfMockExecutor{html: botManagementPage})
	if err != nil || !result.Solved {
		t.Fatalf("a page carrying only the Bot Management script read as still challenged: %+v, %v", result, err)
	}
}

type unreadablePage struct{ jsMockPage }

func (p *unreadablePage) HTMLWithin(time.Duration) (string, error) {
	return "", errors.New("read timed out")
}

// A failed read is no evidence the challenge cleared; on a localized page the
// English-title fallback would otherwise call it solved.
func TestCloudflareSolveDoesNotCallAnUnreadablePageSolved(t *testing.T) {
	page := &unreadablePage{jsMockPage{title: "Einen Moment bitte…", url: "https://example.com/"}}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()

	result, _ := (&Cloudflare{}).Solve(ctx, page, &cfMockExecutor{html: germanInterstitial})
	if result.Solved {
		t.Fatalf("reported solved although the page could not be read: %+v", result)
	}
}
