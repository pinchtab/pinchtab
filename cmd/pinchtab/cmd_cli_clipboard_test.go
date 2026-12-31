package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClipboardWritePrintsOnlyItsOwnLine(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","length":5}`))
	}))
	defer srv.Close()

	out := captureStdout(t, func() { clipboardWrite(srv.Client(), srv.URL, "", []string{"hello"}, false) })
	if strings.TrimSpace(out) != "Clipboard updated" {
		t.Fatalf("stdout = %q, want only the Clipboard updated line", out)
	}
}

func TestClipboardPastePostsTheTabAndReportsTheDelivery(t *testing.T) {
	var got struct {
		method, path, body string
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got.method, got.path, got.body = r.Method, r.URL.Path, string(raw)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"tabId":"tab1","delivery":"insert-text","length":10}`))
	}))
	defer srv.Close()

	out := captureStdout(t, func() { clipboardPaste(srv.Client(), srv.URL, "", "tab1", false) })
	if got.method != http.MethodPost || got.path != "/clipboard/paste" || !strings.Contains(got.body, `"tabId":"tab1"`) {
		t.Fatalf("paste must POST /clipboard/paste with the tab, got %s %s %s", got.method, got.path, got.body)
	}
	if strings.TrimSpace(out) != "Pasted 10 bytes into tab tab1" {
		t.Fatalf("stdout = %q", out)
	}
}
