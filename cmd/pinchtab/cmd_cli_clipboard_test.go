package main

import (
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

	out := captureStdout(t, func() { clipboardWrite(srv.Client(), srv.URL, "", []string{"hello"}) })
	if strings.TrimSpace(out) != "Clipboard updated" {
		t.Fatalf("stdout = %q, want only the Clipboard updated line", out)
	}
}
