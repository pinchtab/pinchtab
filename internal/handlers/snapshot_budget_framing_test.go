package handlers

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/config"
	"github.com/pinchtab/pinchtab/internal/idpi"
)

// framingProbeNodes is a page's worth of compact nodes: small individually, which
// is exactly the case where a header is not a rounding error.
func framingProbeNodes(count int) []bridge.A11yNode {
	nodes := make([]bridge.A11yNode, 0, count)
	for i := 0; i < count; i++ {
		nodes = append(nodes, bridge.A11yNode{
			Ref:  fmt.Sprintf("e%d", i),
			Role: []string{"heading", "link", "button", "textbox"}[i%4],
			Name: "Compare plans and pricing",
		})
	}
	return nodes
}

// maxTokens is documented as a ceiling on the response. It was a ceiling on the
// part of the response made of nodes: the tree was fitted to the budget and the
// header was then written on top of it.
//
// The header carries the page title and URL, so the overshoot is page-dependent
// rather than a constant. Measured through a real browser on a page with an
// ordinary marketing title and a nested path, a budget of 100 returned ~142
// tokens - 182 bytes of header against 386 bytes of nodes that were themselves
// correctly under budget.
//
// This drives the same two pieces the handler does, at the same sizes, and holds
// the whole reply to the number that was asked for.
func TestSnapshotBudgetCoversTheFramingNotJustTheNodes(t *testing.T) {
	h := &Handlers{
		Config:    &config.RuntimeConfig{},
		IDPIGuard: idpi.NewGuard(config.IDPIConfig{}, nil),
	}
	const (
		title = "Enterprise Platform Pricing, Plans and Frequently Asked Questions"
		url   = "https://example.com/a-fairly-long-marketing-path/with-nested-segments/"
	)
	nodes := framingProbeNodes(80)

	for _, format := range []string{"compact", "text"} {
		for _, budget := range []int{100, 150, 300, 600} {
			t.Run(fmt.Sprintf("%s/%d", format, budget), func(t *testing.T) {
				nodeBudget := h.snapshotNodeBudget(format, "", title, url, len(nodes), nil, "", nil, budget)
				kept, truncated := bridge.TruncateToTokens(nodes, nodeBudget, format)

				header := snapshotCompactHeader(title, url, len(kept), nil)
				if format == "text" {
					header = snapshotTextHeader(title, url, len(kept), nil)
				}
				framing := snapshotFraming(format, header, "", nil, truncated, budget)

				var body string
				if format == "text" {
					body = bridge.FormatSnapshotText(kept)
				} else {
					body = bridge.FormatSnapshotCompact(kept)
				}

				total := estimateSnapshotTokens(len(framing) + len(body))
				if total > budget {
					t.Errorf("%s budget=%d: reply is ~%d tokens (%d%% of budget) - framing ~%d + nodes ~%d; the budget is a ceiling on the reply",
						format, budget, total, total*100/budget,
						estimateSnapshotTokens(len(framing)), estimateSnapshotTokens(len(body)))
				}
				t.Logf("%-7s budget=%3d -> reply ~%3d tokens (%3d%%), framing ~%2d, %d/%d nodes",
					format, budget, total, total*100/budget, estimateSnapshotTokens(len(framing)), len(kept), len(nodes))
			})
		}
	}
}

// The framing is priced by building it, so a change to what the handler writes
// changes the charge with it. This pins that the reserve is that string's length
// and not a second description of it - the failure mode nodeCost already avoids
// by rendering through appendNode.
func TestFramingReserveIsTheFramingItself(t *testing.T) {
	h := &Handlers{
		Config:    &config.RuntimeConfig{},
		IDPIGuard: idpi.NewGuard(config.IDPIConfig{}, nil),
	}
	const title, url = "Title", "https://example.com/p"

	for _, format := range []string{"compact", "text"} {
		header := snapshotCompactHeader(title, url, 7, nil)
		if format == "text" {
			header = snapshotTextHeader(title, url, 7, nil)
		}
		want := len(snapshotFraming(format, header, "", nil, true, 500))
		got := h.snapshotFramingReserve(format, "", title, url, 7, nil, "", nil, 500)
		if got != want {
			t.Errorf("%s: reserved %d bytes but the framing it writes is %d", format, got, want)
		}
	}
}

// The untrusted-content wrapper is part of the reply and is decided by config, not
// by the scan, so it can be and is charged. Leaving it out would put the ceiling
// back over by an advisory paragraph - the larger of the two framings.
func TestFramingReserveChargesTheUntrustedContentWrapper(t *testing.T) {
	const title, url = "Title", "https://example.com/p"
	plain := &Handlers{
		Config:    &config.RuntimeConfig{},
		IDPIGuard: idpi.NewGuard(config.IDPIConfig{}, nil),
	}
	wrapping := &Handlers{
		Config:    &config.RuntimeConfig{IDPI: config.IDPIConfig{Enabled: true, WrapContent: true}},
		IDPIGuard: idpi.NewGuard(config.IDPIConfig{Enabled: true, WrapContent: true}, nil),
	}

	bare := plain.snapshotFramingReserve("compact", "", title, url, 7, nil, "", nil, 500)
	wrapped := wrapping.snapshotFramingReserve("compact", "", title, url, 7, nil, "", nil, 500)
	if wrapped <= bare {
		t.Fatalf("wrapping config reserved %d bytes, no more than the %d reserved without it", wrapped, bare)
	}
	if overhead := wrapped - bare; overhead < 100 {
		t.Errorf("wrapper charged only %d bytes; the advisory alone is larger than that", overhead)
	}
}

// json and yaml carry no plain-text header or advisory, so neither gives up node
// budget to framing it never sends. json
// is the default format: charging it the compact header and the advisory left a
// 100-token budget with no nodes at all on a long title and URL.
func TestNodeBudgetIsNotChargedFramingTheReplyDoesNotCarry(t *testing.T) {
	h := &Handlers{
		Config:    &config.RuntimeConfig{IDPI: config.IDPIConfig{Enabled: true, WrapContent: true}},
		IDPIGuard: idpi.NewGuard(config.IDPIConfig{Enabled: true, WrapContent: true}, nil),
	}
	const (
		title = "Enterprise Platform Pricing, Plans and Frequently Asked Questions"
		url   = "https://example.com/a-fairly-long-marketing-path/with-nested-segments/"
	)

	for _, format := range []string{"json", "yaml"} {
		if got := h.snapshotNodeBudget(format, "", title, url, 80, nil, "", nil, 100); got != 100 {
			t.Errorf("format=%s: node budget %d, want the full 100", format, got)
		}
	}
	if got := h.snapshotNodeBudget("compact", "", title, url, 80, nil, "", nil, 100); got >= 100 {
		t.Errorf("compact: node budget %d, want the framing reserved out of 100", got)
	}
}

type diffBudgetBridge struct {
	*mockBridge
	title, url    string
	current, prev []bridge.A11yNode
}

func (b *diffBudgetBridge) Snapshot(context.Context, string, string, bridge.ContentParams) (*bridge.SnapshotResult, error) {
	return &bridge.SnapshotResult{Nodes: slices.Clone(b.current), URL: b.url, Title: b.title}, nil
}

func (b *diffBudgetBridge) GetRefCache(string) *bridge.RefCache {
	return &bridge.RefCache{Nodes: b.prev}
}

// A compact diff adds header counts, a [+] or [~] marker per changed node and a
// "# removed:" line to the plain compact reply; after a navigation that dropped
// forty refs a 100-token budget came back well over 100. Removals are diffed
// against the untruncated tree, so a node the budget cut is still on the page and
// must not be reported as removed.
func TestCompactDiffReplyStaysWithinMaxTokens(t *testing.T) {
	for _, budget := range []int{100, 300, 600} {
		t.Run(fmt.Sprint(budget), func(t *testing.T) { requireCompactDiffWithinBudget(t, budget) })
	}
}

func requireCompactDiffWithinBudget(t *testing.T, budget int) {
	footer := bridge.A11yNode{Ref: "e999", Role: "generic", Name: "Footer sitemap", NodeID: 999, Hidden: true}
	stub := &diffBudgetBridge{
		mockBridge: &mockBridge{},
		title:      "Enterprise Platform Pricing, Plans and Frequently Asked Questions",
		url:        "https://example.com/a-fairly-long-marketing-path/with-nested-segments/",
		current:    append(framingProbeNodes(80), footer),
		prev:       []bridge.A11yNode{footer},
	}
	for i := range 40 {
		stub.prev = append(stub.prev, bridge.A11yNode{Ref: fmt.Sprintf("e%d", 500+i), Role: "link", Name: fmt.Sprintf("Old item %d", i), NodeID: int64(500 + i)})
	}
	h := New(stub, &config.RuntimeConfig{
		ActionTimeout:     5 * time.Second,
		DefaultBrowser:    config.BrowserGhostChrome,
		BrowsersAvailable: []string{config.BrowserGhostChrome},
		StateDir:          t.TempDir(),
	}, nil, nil, nil)

	w := httptest.NewRecorder()
	h.HandleSnapshot(w, httptest.NewRequest("GET", fmt.Sprintf("/snapshot?tabId=tab1&format=compact&diff=true&maxTokens=%d", budget), nil))
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, "# removed:") {
		t.Fatalf("status %d, no compact diff reply:\n%s", w.Code, body)
	}

	if total := estimateSnapshotTokens(len(body)); total > budget {
		t.Errorf("compact diff reply is ~%d tokens against a budget of %d:\n%s", total, budget, body)
	}
	if strings.Contains(body, footer.Name) {
		t.Fatalf("footer survived the budget; the fixture no longer exercises a budget-cut node:\n%s", body)
	}
	if strings.Contains(body, footer.Ref) {
		t.Errorf("budget-cut node %s listed as removed:\n%s", footer.Ref, body)
	}
	if budget == 100 && !strings.Contains(body, "more\n") {
		t.Errorf("removed line lists every ref; forty refs do not fit half of a %d-token budget:\n%s", budget, body)
	}
}

func TestSnapshotFileBodyStaysWithinTheBudget(t *testing.T) {
	h := &Handlers{
		Config:    &config.RuntimeConfig{},
		IDPIGuard: idpi.NewGuard(config.IDPIConfig{}, nil),
	}
	const (
		title = "Enterprise Platform Pricing, Plans and Frequently Asked Questions"
		url   = "https://example.com/a-fairly-long-marketing-path/with-nested-segments/"
	)
	stamp := time.Now().Format(time.RFC3339)
	nodes := framingProbeNodes(80)

	for _, format := range []string{"compact", "text"} {
		for _, budget := range []int{100, 300} {
			nodeBudget := h.snapshotNodeBudget(format, stamp, title, url, len(nodes), nil, "", nil, budget)
			kept, truncated := bridge.TruncateToTokens(nodes, nodeBudget, format)
			content, _, _, err := renderSnapshot(format, snapshotRender{
				title: title, url: url, nodes: kept, truncated: truncated, maxTokens: budget, timestamp: stamp,
			})
			if err != nil {
				t.Fatal(err)
			}
			if format == "text" && !strings.Contains(string(content), stamp) {
				t.Fatalf("%s file body lacks its timestamp, so this does not price the file layout:\n%s", format, content)
			}
			if total := estimateSnapshotTokens(len(content)); total > budget {
				t.Errorf("%s file budget=%d: body is ~%d tokens; the budget is a ceiling on the file too", format, budget, total)
			}
		}
	}
}
