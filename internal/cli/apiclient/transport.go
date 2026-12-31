package apiclient

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/pinchtab/pinchtab/internal/api/types"
	"github.com/pinchtab/pinchtab/internal/authn"
)

// request describes a single API call. body is a JSON payload (nil = no body;
// Content-Type is set only when body is non-nil). headers are extra per-call
// headers applied after the standard client headers.
type request struct {
	method  string
	url     string
	query   url.Values
	body    map[string]any
	headers map[string]string
	base    string
	quiet   bool
	vocab   *vocabCapture
	hints   map[string]string
}

type vocabCapture struct {
	implicit bool
}

type RequestOption func(*request)

// CaptureVocab persists a successful response's vocabulary token keyed by the tab
// the server resolved (the X-PinchTab-Tab-Id header), not by how the caller spelled
// --tab. When implicit (no --tab), the resolved tab also becomes the store's
// current pointer, so a later implicit action echoes that tab's token. The token
// is delivered as a response header so it survives every snapshot format,
// including the compact text the CLI defaults to.
func CaptureVocab(implicit bool) RequestOption {
	return func(r *request) { r.vocab = &vocabCapture{implicit: implicit} }
}

func WithQuery(params url.Values) RequestOption {
	return func(r *request) { r.query = params }
}

func WithBody(body map[string]any) RequestOption {
	return func(r *request) { r.body = body }
}

func WithHeaders(headers map[string]string) RequestOption {
	return func(r *request) { r.headers = headers }
}

// WithCodeHint adds guidance the server cannot give because only the caller knows how
// the request was spelled, shown when the response fails with code.
func WithCodeHint(code, hint string) RequestOption {
	return func(r *request) {
		if r.hints == nil {
			r.hints = map[string]string{}
		}
		r.hints[code] = hint
	}
}

func Quiet() RequestOption {
	return func(r *request) { r.quiet = true }
}

func newRequest(method, base, path string, opts ...RequestOption) request {
	r := request{method: method, base: base}
	for _, opt := range opts {
		opt(&r)
	}
	r.url = buildURL(base, path, r.query)
	return r
}

func buildURL(base, path string, params url.Values) string {
	u := base + path
	if len(params) > 0 {
		u += "?" + params.Encode()
	}
	return u
}

// doRequest builds and executes the request and reads the body. It does NOT
// interpret the status code or print anything — callers apply their own
// error/render policy.
func doRequest(client *http.Client, token string, r request) (int, []byte, error) {
	var bodyReader io.Reader
	if r.body != nil {
		data, err := json.Marshal(r.body)
		if err != nil {
			return 0, nil, fmt.Errorf("encode request body for %s: %w", r.url, err)
		}
		bodyReader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(r.method, r.url, bodyReader)
	if err != nil {
		return 0, nil, fmt.Errorf("build request: %w", err)
	}
	if r.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	setClientHeaders(req, token)
	for key, value := range r.headers {
		req.Header.Set(key, value)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	// A short read is a failed request, never a body: a connection dropping
	// mid-response would otherwise reach the caller as a fragment carrying its
	// status, and the CLI would parse or print the fragment as the answer.
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("read response from %s: %w", r.url, err)
	}
	if r.vocab != nil && resp.StatusCode < http.StatusBadRequest {
		storeVocabToken(r.base, resp.Header.Get(vocabTabIDHeader), resp.Header.Get(vocabHeader), r.vocab.implicit)
	}
	return resp.StatusCode, body, nil
}

func setClientHeaders(req *http.Request, token string) {
	req.Header.Set(types.HeaderSource, "client")
	if auth := authn.AuthorizationHeaderValue(token); auth != "" {
		req.Header.Set("Authorization", auth)
	}
}
