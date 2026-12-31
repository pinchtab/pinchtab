package handlers

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/pinchtab/pinchtab/internal/config"
)

func TestQueryDecoderValidAndDefaults(t *testing.T) {
	q := url.Values{}
	q.Set("flag", "TRUE")
	q.Set("ratio", "1.5")
	q.Set("count", "42")
	q.Set("big", "9000000000")
	// "missing" / "blank" intentionally absent or empty → keep defaults.
	q.Set("blank", "")

	d := newQueryDecoder(q)
	flag := false
	ratio := 0.0
	count := 0
	var big int64
	missingBool := true // default preserved when absent
	d.Bool("flag", &flag)
	d.Float("ratio", &ratio)
	d.Int("count", &count)
	d.Int64("big", &big)
	d.Bool("missing", &missingBool)
	d.Bool("blank", &missingBool)
	if err := d.Err(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !flag || ratio != 1.5 || count != 42 || big != 9000000000 || !missingBool {
		t.Fatalf("decoded wrong: flag=%v ratio=%v count=%v big=%v missing=%v", flag, ratio, count, big, missingBool)
	}
}

func TestQueryDecoderBoolLiteralSuperset(t *testing.T) {
	// The decoder must accept every truthy literal the old ad-hoc parsers did
	// (case-insensitive true + "1"), so no previously-valid request regresses.
	for _, raw := range []string{"true", "True", "TRUE", "tRuE", "1", "t"} {
		q := url.Values{}
		q.Set("b", raw)
		d := newQueryDecoder(q)
		got := false
		d.Bool("b", &got)
		if err := d.Err(); err != nil || !got {
			t.Fatalf("%q: got=%v err=%v, want true/nil", raw, got, err)
		}
	}
}

func TestQueryDecoderMalformedRejected(t *testing.T) {
	cases := []struct{ key, val string }{
		{"b", "yes"}, // not a bool literal
		{"f", "abc"},
		{"i", "1.5"},
		{"i64", "x"},
	}
	for _, c := range cases {
		q := url.Values{}
		q.Set(c.key, c.val)
		d := newQueryDecoder(q)
		var b bool
		var f float64
		var i int
		var i64 int64
		d.Bool("b", &b)
		d.Float("f", &f)
		d.Int("i", &i)
		d.Int64("i64", &i64)
		if d.Err() == nil {
			t.Fatalf("%s=%q: expected error, got nil", c.key, c.val)
		}
	}
}

func TestQueryTruthyLenient(t *testing.T) {
	// queryTruthy never errors: unrecognized → false (the body-less flag
	// endpoints' contract).
	truthy := []string{"1", "t", "true", "True", "TRUE"}
	falsy := []string{"", "0", "false", "yes", "banana", "2"}
	for _, v := range truthy {
		if !queryTruthy(v) {
			t.Errorf("queryTruthy(%q) = false, want true", v)
		}
	}
	for _, v := range falsy {
		if queryTruthy(v) {
			t.Errorf("queryTruthy(%q) = true, want false", v)
		}
	}
}

func TestPostActionQueryRefusalPointsBodyFieldsAtTheBody(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{ActionTimeout: time.Second}, nil, nil, nil)
	for _, tc := range []struct {
		name, method, target string
		want                 []string
		notWant              []string
	}{
		{
			name: "single POST with a body field", method: http.MethodPost, target: "/action?tabId=T",
			want:    []string{"tabId belongs in the JSON body, not the query", "POST /action reads only browser, owner from the query"},
			notWant: []string{"did you mean", "send the request as POST"},
		},
		{
			name: "batch POST with a truncated body field", method: http.MethodPost, target: "/actions?tab=T",
			want:    []string{"tab is not a parameter of POST /actions (did you mean tabId? it belongs in the JSON body)"},
			notWant: []string{"did you mean tab?"},
		},
		{
			name: "single POST with a misspelled query key", method: http.MethodPost, target: "/action?ownr=agent",
			want:    []string{"ownr is not a parameter of POST /action (did you mean owner?)"},
			notWant: []string{"belongs in the JSON body"},
		},
		{
			name: "GET with a misspelled field", method: http.MethodGet, target: "/action?kind=click&tabb=T",
			want: []string{"tabb (did you mean tabId?)"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.target, strings.NewReader(`{"kind":"scroll","scrollY":400}`))
			rec := httptest.NewRecorder()
			if strings.HasPrefix(tc.target, "/actions") {
				h.HandleActions(rec, req)
			} else if _, ok := decodeActionRequest(rec, req); ok {
				t.Fatalf("%s %s was accepted", tc.method, tc.target)
			}
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			for _, s := range tc.want {
				if !strings.Contains(body, s) {
					t.Errorf("refusal lacks %q: %s", s, body)
				}
			}
			for _, s := range tc.notWant {
				if strings.Contains(body, s) {
					t.Errorf("refusal carries %q: %s", s, body)
				}
			}
		})
	}
}
