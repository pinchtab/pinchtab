package handlers

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pinchtab/pinchtab/internal/config"
	"github.com/pinchtab/pinchtab/internal/testbrowser"
)

func TestHandleSnapshot_NoTab(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/snapshot", nil)
	w := httptest.NewRecorder()
	h.HandleSnapshot(w, req)
	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

func TestHandleSnapshot_WithFilter(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/snapshot?filter=interactive&format=compact", nil)
	w := httptest.NewRecorder()
	h.HandleSnapshot(w, req)
	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

func TestHandleSnapshot_FileOutput_NoTab(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{StateDir: "/tmp"}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/snapshot?output=file", nil)
	w := httptest.NewRecorder()
	h.HandleSnapshot(w, req)
	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

func TestHandleSnapshot_PathTraversal(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{StateDir: "/tmp/pinchtab-test"}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/snapshot?output=file&path=../../etc/passwd", nil)
	w := httptest.NewRecorder()
	h.HandleSnapshot(w, req)
	// Should fail — either 404 (no tab) or 400 (path traversal)
	if w.Code == http.StatusOK {
		t.Error("expected error for path traversal")
	}
}

func TestHandleTabSnapshot_MissingTabID(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/tabs//snapshot", nil)
	w := httptest.NewRecorder()
	h.HandleTabSnapshot(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestHandleTabSnapshot_NoTab(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/tabs/tab_123/snapshot", nil)
	req.SetPathValue("id", "tab_123")
	w := httptest.NewRecorder()
	h.HandleTabSnapshot(w, req)
	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

func TestHandleSnapshotScopesASemanticSelectorInsideTheDialog(t *testing.T) {
	ctx := testbrowser.Context(t)
	ctx, cancelTimeout := context.WithTimeout(ctx, 30*time.Second)
	t.Cleanup(cancelTimeout)
	html := `<button id="background">Cancel</button><p>Background only</p>
		<div role="dialog" aria-modal="true" style="position:fixed;inset:10px;z-index:50;background:white">
			<button id="inside">Cancel</button><p>Dialog only</p>
		</div>`
	if err := chromedp.Run(ctx,
		chromedp.Navigate("data:text/html;base64,"+base64.StdEncoding.EncodeToString([]byte(html))),
		chromedp.WaitVisible("#inside", chromedp.ByID)); err != nil {
		t.Fatal(err)
	}
	h := newBrowserHandler(t, ctx, "tab-dialog")
	h.Matcher = namedMatcher{name: "Cancel", score: 0.9}

	w := httptest.NewRecorder()
	h.HandleSnapshot(w, httptest.NewRequest(http.MethodGet, "/snapshot?tabId=tab-dialog&selector="+url.QueryEscape("find:cancel button"), nil))
	if w.Code != http.StatusOK {
		t.Fatalf("snapshot = %d %s, want 200", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "Cancel") || strings.Contains(body, "Dialog only") || strings.Contains(body, "Background only") {
		t.Fatalf("snapshot did not scope to the dialog's match: %s", body)
	}

	h.Matcher = namedMatcher{name: "Cancel", score: 0.4}
	w = httptest.NewRecorder()
	h.HandleSnapshot(w, httptest.NewRequest(http.MethodGet, "/snapshot?tabId=tab-dialog&selector="+url.QueryEscape("find:cancel button"), nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Cancel") {
		t.Fatalf("low-confidence match inside the dialog = %d %s, want 200 with the best match like an unscoped read", w.Code, w.Body.String())
	}

	h.Matcher = namedMatcher{name: "Background only", score: 0.9}
	w = httptest.NewRecorder()
	h.HandleSnapshot(w, httptest.NewRequest(http.MethodGet, "/snapshot?tabId=tab-dialog&selector="+url.QueryEscape("find:background text"), nil))
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), CodeElementNotFound) {
		t.Fatalf("match outside the dialog = %d %s, want 404 element_not_found", w.Code, w.Body.String())
	}
}
