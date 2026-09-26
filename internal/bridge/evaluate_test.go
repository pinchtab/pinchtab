package bridge

import (
	"context"
	"encoding/base64"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/pinchtab/pinchtab/internal/config"
	"github.com/pinchtab/pinchtab/internal/testbrowser"
)

func newEvalPage(t *testing.T) context.Context {
	t.Helper()
	alloc, cancelAlloc := chromedp.NewExecAllocator(context.Background(), append(
		chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(testbrowser.Path(t)),
		chromedp.Flag("headless", true),
		chromedp.Flag("no-sandbox", true),
	)...)
	t.Cleanup(cancelAlloc)
	ctx, cancel := chromedp.NewContext(alloc)
	t.Cleanup(cancel)
	ctx, cancelTimeout := context.WithTimeout(ctx, 30*time.Second)
	t.Cleanup(cancelTimeout)
	page := `<!doctype html><p id="p">hi</p>`
	if err := chromedp.Run(ctx, chromedp.Navigate("data:text/html;base64,"+base64.StdEncoding.EncodeToString([]byte(page)))); err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestEvaluateDetailReportsUnserializableLiteralsAndTypes(t *testing.T) {
	ctx := newEvalPage(t)
	b := New(context.Background(), nil, &config.RuntimeConfig{})
	for _, await := range []bool{false, true} {
		opts := EvalOpts{AwaitPromise: await}
		for _, tc := range []struct {
			expr    string
			result  any
			literal string
			typ     string
		}{
			{"NaN", "NaN", "NaN", "number"},
			{"10n", "10n", "10n", "bigint"},
			{"-0", "-0", "-0", "number"},
			{"Infinity", "Infinity", "Infinity", "number"},
			{"-Infinity", "-Infinity", "-Infinity", "number"},
			{"undefined", nil, "", "undefined"},
			{"1+1", float64(2), "", "number"},
			{"null", nil, "", "object"},
		} {
			t.Run(tc.expr, func(t *testing.T) {
				var result any
				detail, err := b.EvaluateDetail(ctx, tc.expr, &result, opts)
				if err != nil {
					t.Fatalf("EvaluateDetail(await=%v): %v", await, err)
				}
				if result != tc.result {
					t.Errorf("await=%v result = %#v, want %#v", await, result, tc.result)
				}
				if detail.Unserializable != tc.literal {
					t.Errorf("await=%v unserializable = %q, want %q", await, detail.Unserializable, tc.literal)
				}
				if detail.Type != tc.typ {
					t.Errorf("await=%v type = %q, want %q", await, detail.Type, tc.typ)
				}
			})
		}
	}
}

func TestEvaluateDetailDescribesADOMNode(t *testing.T) {
	ctx := newEvalPage(t)
	b := New(context.Background(), nil, &config.RuntimeConfig{})
	for _, await := range []bool{false, true} {
		var result any
		detail, err := b.EvaluateDetail(ctx, `document.getElementById("p")`, &result, EvalOpts{AwaitPromise: await})
		if err != nil {
			t.Fatalf("EvaluateDetail(await=%v): %v", await, err)
		}
		if detail.Subtype != "node" || detail.Description != "p#p" {
			t.Errorf("await=%v node detail = %+v, want subtype node and description p#p", await, detail)
		}
		if m, ok := result.(map[string]any); !ok || len(m) != 0 {
			t.Errorf("await=%v node result = %#v, want the {} the value path returned before", await, result)
		}
	}
}
