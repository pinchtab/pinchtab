package handlers

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/pinchtab/pinchtab/internal/audit"
	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/config"
)

type refCacheBridge struct {
	mockBridge
	caches map[string]*bridge.RefCache
}

func (b *refCacheBridge) GetRefCache(tabID string) *bridge.RefCache { return b.caches[tabID] }
func (b *refCacheBridge) SetRefCache(tabID string, cache *bridge.RefCache) {
	b.caches[tabID] = cache
}

func axNode(id, role, name string, backendID int64, children ...string) bridge.RawAXNode {
	n := bridge.RawAXNode{
		NodeID:           id,
		Role:             &bridge.RawAXValue{Value: json.RawMessage(`"` + role + `"`)},
		BackendDOMNodeID: backendID,
		ChildIDs:         children,
	}
	if name != "" {
		n.Name = &bridge.RawAXValue{Value: json.RawMessage(`"` + name + `"`)}
	}
	return n
}

func emptyLinkPage() []bridge.RawAXNode {
	return []bridge.RawAXNode{
		axNode("root", "WebArea", "Page", 1, "img", "btn", "input", "link", "add", "gone"),
		axNode("img", "image", "", 2),
		axNode("btn", "button", "", 3),
		axNode("input", "textbox", "", 4),
		axNode("link", "link", "", 5),
		axNode("add", "button", "Add", 6),
		axNode("gone", "button", "Gone", 7),
	}
}

func TestStoreAuditRefs_SampleRefResolvesToAuditedElement(t *testing.T) {
	b := &refCacheBridge{caches: map[string]*bridge.RefCache{}}
	h := New(b, &config.RuntimeConfig{}, nil, nil, nil)

	cache := h.storeAuditRefs("tab1", emptyLinkPage())
	report := audit.EvaluateA11y(cache.Nodes, audit.PageFacts{})

	var linkRef string
	for _, f := range report.Findings {
		for _, sample := range f.Samples {
			if strings.HasPrefix(sample, "link ") {
				linkRef = strings.TrimPrefix(sample, "link ")
			}
		}
	}
	if linkRef == "" {
		t.Fatalf("no empty-link sample ref in %+v", report.Findings)
	}
	stored := b.caches["tab1"]
	if stored == nil {
		t.Fatal("audit did not store the tab's ref cache")
	}
	if got := stored.Refs[linkRef]; got != 5 {
		t.Fatalf("stored cache resolves %s to backend node %d, want the empty link (5)", linkRef, got)
	}
	if stored.DomEpoch == "" {
		t.Fatal("stored cache carries no vocab token")
	}
}

func TestStoreAuditRefs_ReepochsAFreshDocument(t *testing.T) {
	b := &refCacheBridge{caches: map[string]*bridge.RefCache{}}
	h := New(b, &config.RuntimeConfig{}, nil, nil, nil)

	first := h.storeAuditRefs("tab1", emptyLinkPage())
	second := h.storeAuditRefs("tab1", []bridge.RawAXNode{
		axNode("root", "WebArea", "Other", 100, "b"),
		axNode("b", "button", "Only", 101),
	})
	if first.DomEpoch == second.DomEpoch {
		t.Fatal("a fresh document kept the previous vocab token")
	}
}
