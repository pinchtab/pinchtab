package observe

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/chromedp"
)

func TestTheDetachedProbeReturnsItsDeadlineRatherThanNoBox(t *testing.T) {
	f := newScrollFixtureFrom(t, `<body><button id="target">target</button><button id="hidden" style="display:none">hidden</button></body>`, 0, 0)
	var nodes []*cdp.Node
	if err := chromedp.Run(f.ctx, chromedp.Nodes("#hidden", &nodes, chromedp.ByQuery)); err != nil || len(nodes) != 1 {
		t.Fatalf("hidden node lookup: %v (%d nodes)", err, len(nodes))
	}
	hidden := int64(nodes[0].BackendNodeID)

	expired, cancel := context.WithDeadline(f.ctx, time.Now().Add(-time.Second))
	defer cancel()
	err := noBoxOrDetached(expired, hidden)

	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrNoBoxModel) {
		t.Fatalf("probe past its deadline = %v, want context.DeadlineExceeded and not ErrNoBoxModel", err)
	}
	if err := noBoxOrDetached(f.ctx, hidden); !errors.Is(err, ErrNoBoxModel) {
		t.Fatalf("probe on a live display:none node = %v, want ErrNoBoxModel", err)
	}
}
