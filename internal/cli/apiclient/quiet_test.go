package apiclient

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestQuietSuppressesRenderingOnEveryMethod(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"marker":"rendered"}`))
	}))
	defer srv.Close()
	client := srv.Client()

	calls := map[string]func(opts ...RequestOption){
		"GET":    func(opts ...RequestOption) { DoGet(client, srv.URL, "", "/x", nil, opts...) },
		"POST":   func(opts ...RequestOption) { DoPost(client, srv.URL, "", "/x", map[string]any{}, opts...) },
		"DELETE": func(opts ...RequestOption) { DoDelete(client, srv.URL, "", "/x", nil, opts...) },
	}
	for method, call := range calls {
		if out := stdoutOf(t, func() { call() }); !strings.Contains(out, "rendered") {
			t.Errorf("%s without Quiet printed %q, want the reply rendered", method, out)
		}
		if out := stdoutOf(t, func() { call(Quiet()) }); out != "" {
			t.Errorf("%s with Quiet printed %q, want nothing", method, out)
		}
	}
}

func stdoutOf(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = orig }()
	fn()
	_ = w.Close()
	out, _ := io.ReadAll(r)
	return string(out)
}
