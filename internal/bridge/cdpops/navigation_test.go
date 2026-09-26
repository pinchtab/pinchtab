package cdpops

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/pinchtab/pinchtab/internal/testbrowser"
)

func readyWaiter() *navigationLifecycleWaiter {
	return &navigationLifecycleWaiter{mainFrame: "main", ready: make(chan struct{})}
}

func waitNow(t *testing.T, w *navigationLifecycleWaiter) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := w.wait(ctx)
	return err
}

func TestWaiterFailsAMainFrameErrorPageWithTheDocumentNetCode(t *testing.T) {
	w := readyWaiter()
	w.onEvent(&network.EventRequestWillBeSent{RequestID: "img", Type: network.ResourceTypeImage, FrameID: "main"})
	w.onEvent(&network.EventLoadingFailed{RequestID: "img", ErrorText: "net::ERR_NAME_NOT_RESOLVED"})
	w.onEvent(&network.EventRequestWillBeSent{RequestID: "doc", Type: network.ResourceTypeDocument, FrameID: "main"})
	w.onEvent(&network.EventLoadingFailed{RequestID: "doc", ErrorText: "net::ERR_CONNECTION_REFUSED"})
	w.onEvent(&page.EventFrameNavigated{Frame: &cdp.Frame{ID: "main", URL: "chrome-error://chromewebdata/", UnreachableURL: "http://127.0.0.1:1/x"}})

	err := waitNow(t, w)
	if !errors.Is(err, ErrPageLoadFailed) || !strings.Contains(err.Error(), "net::ERR_CONNECTION_REFUSED") {
		t.Fatalf("err = %v, want ErrPageLoadFailed carrying the document's net::ERR_CONNECTION_REFUSED", err)
	}
}

func TestWaiterNamesTheUnreachableURLWhenNoNetCodeWasCaptured(t *testing.T) {
	w := readyWaiter()
	w.onEvent(&page.EventFrameNavigated{Frame: &cdp.Frame{ID: "main", URL: "chrome-error://chromewebdata/", UnreachableURL: "http://127.0.0.1:1/x"}})

	err := waitNow(t, w)
	if !errors.Is(err, ErrPageLoadFailed) || !strings.Contains(err.Error(), "http://127.0.0.1:1/x") {
		t.Fatalf("err = %v, want ErrPageLoadFailed naming the unreachable url", err)
	}
}

func TestWaiterIgnoresASubframeErrorPage(t *testing.T) {
	w := readyWaiter()
	w.onEvent(&page.EventFrameNavigated{Frame: &cdp.Frame{ID: "child", ParentID: "main", URL: "chrome-error://chromewebdata/"}})
	w.onEvent(&page.EventFrameNavigated{Frame: &cdp.Frame{ID: "main", URL: "http://example.test/"}})
	w.onEvent(&page.EventLifecycleEvent{FrameID: "main", Name: "DOMContentLoaded"})

	if err := waitNow(t, w); err != nil {
		t.Fatalf("a subframe error page failed the main-frame navigation: %v", err)
	}
}

func refusedURL(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return "http://" + addr + "/x"
}

func browserTab(t *testing.T) context.Context {
	t.Helper()
	alloc, cancelAlloc := chromedp.NewExecAllocator(context.Background(), append(
		chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(testbrowser.Path(t)),
		chromedp.UserDataDir(testbrowser.ProfileDir(t)),
		chromedp.Flag("headless", true),
		chromedp.Flag("no-sandbox", true),
	)...)
	ctx, cancelBrowser := chromedp.NewContext(alloc)
	ctx, cancelTimeout := context.WithTimeout(ctx, 30*time.Second)
	t.Cleanup(func() {
		cancelTimeout()
		cancelBrowser()
		cancelAlloc()
	})
	if err := chromedp.Run(ctx, network.Enable()); err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestNavigatingToARefusedPortReportsThePageLoadFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<!doctype html><title>loaded</title>"))
	}))
	t.Cleanup(server.Close)

	for _, tc := range []struct {
		name        string
		loadedFirst bool
	}{
		{"fresh tab replacing the initial blank entry", false},
		{"tab with history", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := browserTab(t)
			if tc.loadedFirst {
				if _, err := NavigatePage(ctx, server.URL); err != nil {
					t.Fatal(err)
				}
			}
			replaces, err := shouldReplaceInitialBlankNavigation(ctx)
			if err != nil || replaces == tc.loadedFirst {
				t.Fatalf("replace-initial-blank = %v (%v); the case does not exercise its branch", replaces, err)
			}

			_, err = NavigatePageWithRedirectLimit(ctx, refusedURL(t), -1)
			if !errors.Is(err, ErrPageLoadFailed) || !strings.Contains(err.Error(), "net::ERR_CONNECTION_REFUSED") {
				t.Fatalf("err = %v, want ErrPageLoadFailed carrying net::ERR_CONNECTION_REFUSED", err)
			}
		})
	}
}

func TestDispatchingToARefusedPortReportsThePageLoadFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<!doctype html><title>loaded</title>"))
	}))
	t.Cleanup(server.Close)

	ctx := browserTab(t)
	if _, err := NavigatePage(ctx, server.URL); err != nil {
		t.Fatal(err)
	}

	err := DispatchNavigation(ctx, refusedURL(t))
	if !errors.Is(err, ErrPageLoadFailed) || !strings.Contains(err.Error(), "net::ERR_CONNECTION_REFUSED") {
		t.Fatalf("err = %v, want ErrPageLoadFailed carrying net::ERR_CONNECTION_REFUSED", err)
	}
}
