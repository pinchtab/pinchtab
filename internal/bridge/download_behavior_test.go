package bridge

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	bridgeruntime "github.com/pinchtab/pinchtab/internal/bridge/runtime"
	"github.com/pinchtab/pinchtab/internal/config"
	"github.com/pinchtab/pinchtab/internal/srccensus"
	"github.com/pinchtab/pinchtab/internal/testbrowser"
)

const downloadPage = `<a id="l" href="/%s" download>dl</a>
<button id="blob" onclick="saveBlob()">blob</button>
<button id="data" onclick="saveData()">data</button>
<script>
function save(href){const a=document.createElement('a');a.href=href;a.download='made.csv';document.body.appendChild(a);a.click()}
function saveBlob(){save(window.URL.createObjectURL(new Blob(['a,b\n1,2\n'])))}
function saveData(){save('data:text/csv,a%%2Cb%%0A1%%2C2%%0A')}
</script>
`

type downloadFixture struct {
	browserCtx context.Context
	pageURL    string
	fileName   string
	content    string
	stateDir   string
	fakeHome   string
	realHome   string
}

func bootDownloadFixture(t *testing.T, allow bool, allowedDomains []string) downloadFixture {
	return bootDownloadFixtureWithHooks(t, allow, allowedDomains, bridgeruntime.Hooks{})
}

func bootDownloadFixtureWithHooks(t *testing.T, allow bool, allowedDomains []string, hooks bridgeruntime.Hooks) downloadFixture {
	t.Helper()
	binary := testbrowser.Path(t)
	realHome, _ := os.UserHomeDir()
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	stateDir := t.TempDir()
	fileName := fmt.Sprintf("pinchtab-guard-%d.csv", time.Now().UnixNano())
	content := "a,b\n1,2\n"

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprintf(w, downloadPage, fileName)
	})
	mux.HandleFunc("/"+fileName, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		w.Header().Set("Content-Disposition", "attachment; filename="+fileName)
		_, _ = fmt.Fprint(w, content)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	cfg := &config.RuntimeConfig{
		DefaultBrowser: config.BrowserChrome, BrowserBinary: binary, ProfileDir: testbrowser.ProfileDir(t), Headless: true,
		StateDir: stateDir, AllowDownload: allow, DownloadAllowedDomains: allowedDomains,
	}
	allocCtx, allocCancel, browserCtx, browserCancel, _, err := bridgeruntime.InitBrowser(cfg, nil, hooks)
	if err != nil {
		t.Fatalf("InitBrowser: %v", err)
	}
	t.Cleanup(func() {
		browserCancel()
		allocCancel()
		_ = allocCtx
	})
	return downloadFixture{browserCtx: browserCtx, pageURL: srv.URL + "/", fileName: fileName, content: content, stateDir: stateDir, fakeHome: fakeHome, realHome: realHome}
}

func (f downloadFixture) clickDownloadLink(t *testing.T) {
	t.Helper()
	f.clickOn(t, f.pageURL, "#l")
}

func (f downloadFixture) clickOn(t *testing.T, pageURL, selector string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(f.browserCtx, 20*time.Second)
	defer cancel()
	if err := chromedp.Run(ctx, chromedp.Navigate(pageURL), chromedp.Click(selector, chromedp.ByQuery)); err != nil {
		t.Fatalf("click %s: %v", selector, err)
	}
	time.Sleep(1500 * time.Millisecond)
}

func (f downloadFixture) homeDownloads() []string {
	var hits []string
	for _, home := range []string{f.fakeHome, f.realHome} {
		if _, err := os.Stat(filepath.Join(home, "Downloads", f.fileName)); err == nil {
			hits = append(hits, filepath.Join(home, "Downloads", f.fileName))
		}
	}
	return hits
}

func (f downloadFixture) pinchtabDownloads(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(bridgeruntime.DownloadsDir(f.stateDir))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestClickDownloadIsDeniedWhenDownloadsAreOff(t *testing.T) {
	f := bootDownloadFixture(t, false, nil)
	f.clickDownloadLink(t)
	if hits := f.homeDownloads(); len(hits) > 0 {
		t.Fatalf("download landed outside PinchTab: %v", hits)
	}
	if got := f.pinchtabDownloads(t); len(got) > 0 {
		t.Fatalf("download landed under the PinchTab downloads dir although allowDownload is off: %v", got)
	}
}

func TestClickDownloadLandsUnderThePinchtabDownloadsDir(t *testing.T) {
	f := bootDownloadFixture(t, true, nil)
	f.clickDownloadLink(t)
	if hits := f.homeDownloads(); len(hits) > 0 {
		t.Fatalf("download landed in a home Downloads folder: %v", hits)
	}
	got := f.pinchtabDownloads(t)
	if len(got) != 1 {
		t.Fatalf("PinchTab downloads dir holds %v, want exactly the clicked file", got)
	}
	body, err := os.ReadFile(filepath.Join(bridgeruntime.DownloadsDir(f.stateDir), got[0]))
	if err != nil || string(body) != f.content {
		t.Fatalf("downloaded file = %q (%v), want %q", body, err, f.content)
	}
}

func TestClickDownloadFromAHostOutsideTheAllowlistIsCancelled(t *testing.T) {
	f := bootDownloadFixture(t, true, []string{"downloads.example.com"})
	f.clickDownloadLink(t)
	if hits := f.homeDownloads(); len(hits) > 0 {
		t.Fatalf("download landed in a home Downloads folder: %v", hits)
	}
	if got := f.pinchtabDownloads(t); len(got) > 0 {
		t.Fatalf("a download from 127.0.0.1 survived the allowlist: %v", got)
	}
}

func TestPageMadeDownloadsAreJudgedByThePageOrigin(t *testing.T) {
	for _, tc := range []struct {
		name    string
		button  string
		allowed []string
		lands   bool
	}{
		{"blob from an allowlisted page", "#blob", []string{"127.0.0.1"}, true},
		{"blob from a page outside the allowlist", "#blob", []string{"downloads.example.com"}, false},
		{"data from an allowlisted page", "#data", []string{"127.0.0.1"}, true},
		{"data from a page outside the allowlist", "#data", []string{"downloads.example.com"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := bootDownloadFixture(t, true, tc.allowed)
			f.clickOn(t, f.pageURL, tc.button)
			got := f.pinchtabDownloads(t)
			if tc.lands && len(got) != 1 {
				t.Fatalf("PinchTab downloads dir holds %v, want the page-made file", got)
			}
			if !tc.lands && len(got) > 0 {
				t.Fatalf("a page-made download from 127.0.0.1 survived the allowlist: %v", got)
			}
			if tc.lands {
				body, err := os.ReadFile(filepath.Join(bridgeruntime.DownloadsDir(f.stateDir), got[0]))
				if err != nil || string(body) != f.content {
					t.Fatalf("downloaded file = %q (%v), want %q", body, err, f.content)
				}
			}
		})
	}
}

func TestBlobDownloadFromAnOpaqueOriginIsCancelled(t *testing.T) {
	f := bootDownloadFixture(t, true, []string{"127.0.0.1", "null"})
	opaquePage := "data:text/html," + url.PathEscape(fmt.Sprintf(downloadPage, f.fileName))
	f.clickOn(t, opaquePage, "#blob")
	if got := f.pinchtabDownloads(t); len(got) > 0 {
		t.Fatalf("a blob:null download survived: %v", got)
	}
}

func TestDisallowedClickDownloadThatCompletesBeforeTheCancelIsRemoved(t *testing.T) {
	hooks := bridgeruntime.Hooks{BeforeDownloadCancel: func(string) { time.Sleep(500 * time.Millisecond) }}
	f := bootDownloadFixtureWithHooks(t, true, []string{"downloads.example.com"}, hooks)
	f.clickDownloadLink(t)
	if got := f.pinchtabDownloads(t); len(got) > 0 {
		t.Fatalf("a download that completed before the cancel survived on disk: %v", got)
	}
}

func TestDownloadPolicyIsAppliedOnEveryBrowserLaunchIncludingCrashRecovery(t *testing.T) {
	runtimePkg := srccensus.Load(t, "runtime", 5)
	sites := runtimePkg.Calls(t, "applyDownloadPolicy")
	if len(sites) != 1 || sites[0].Func != "InitBrowser" {
		t.Fatalf("applyDownloadPolicy call sites = %v, want exactly one inside InitBrowser so every launch path shares it", sites)
	}
	bridgePkg := srccensus.Load(t, ".", 20)
	relaunches := 0
	for _, site := range bridgePkg.Calls(t, "InitBrowser") {
		if site.Func == "EnsureBrowser" {
			relaunches++
		}
	}
	if relaunches == 0 {
		t.Fatalf("crash recovery (EnsureBrowser) no longer relaunches through InitBrowser; the download policy would not be reapplied")
	}
}
