package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestCookiesStorageAndClipboardVerbsAllTakeJSON(t *testing.T) {
	for _, group := range []*cobra.Command{cookiesCmd, storageCmd, clipboardCmd} {
		if len(group.Commands()) == 0 {
			t.Fatalf("%s has no subcommands", group.Name())
		}
		for _, verb := range group.Commands() {
			if verb.Flags().Lookup("json") == nil {
				t.Errorf("%s has no --json flag", verb.CommandPath())
			}
		}
	}
}

func TestClipboardVerbsPrintTheReplyUnderJSONAndTerseTextOtherwise(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/clipboard/read":
			_, _ = w.Write([]byte(`{"text":"hello"}`))
		case "/clipboard/write":
			_, _ = w.Write([]byte(`{"length":5}`))
		case "/clipboard/paste":
			_, _ = w.Write([]byte(`{"length":5,"tabId":"tab1"}`))
		}
	}))
	defer srv.Close()

	for _, tc := range []struct {
		name  string
		run   func(jsonOutput bool)
		terse string
		json  string
	}{
		{"read", func(j bool) { clipboardRead(srv.Client(), srv.URL, "", j) }, "hello\n", `"text": "hello"`},
		{"write", func(j bool) { clipboardWrite(srv.Client(), srv.URL, "", []string{"hello"}, j) }, "Clipboard updated\n", `"length": 5`},
		{"paste", func(j bool) { clipboardPaste(srv.Client(), srv.URL, "", "tab1", j) }, "Pasted 5 bytes into tab tab1\n", `"tabId":"tab1"`},
	} {
		if got := captureStdout(t, func() { tc.run(false) }); got != tc.terse {
			t.Errorf("clipboard %s terse = %q, want %q", tc.name, got, tc.terse)
		}
		if got := captureStdout(t, func() { tc.run(true) }); !strings.Contains(got, tc.json) || strings.Contains(got, tc.terse) {
			t.Errorf("clipboard %s --json = %q, want the reply carrying %s and no terse line", tc.name, got, tc.json)
		}
	}
}
