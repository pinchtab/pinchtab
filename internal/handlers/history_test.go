package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pinchtab/pinchtab/internal/config"
)

type historyEdgeBridge struct {
	mockBridge
	canMove bool
}

func (b *historyEdgeBridge) GoBack(context.Context) (bool, error)    { return b.canMove, nil }
func (b *historyEdgeBridge) GoForward(context.Context) (bool, error) { return b.canMove, nil }
func (b *historyEdgeBridge) CurrentURL(context.Context) (string, error) {
	return "https://example.com/a.html", nil
}

type historyReply struct {
	URL       string `json:"url"`
	Navigated bool   `json:"navigated"`
	Hint      string `json:"hint"`
}

func historyNav(t *testing.T, canMove bool, verb string) historyReply {
	t.Helper()
	h := New(&historyEdgeBridge{canMove: canMove}, &config.RuntimeConfig{ActionTimeout: time.Second}, nil, nil, nil)
	w := httptest.NewRecorder()
	handle := map[string]http.HandlerFunc{"back": h.HandleBack, "forward": h.HandleForward, "reload": h.HandleReload}[verb]
	handle(w, httptest.NewRequest("POST", "/"+verb+"?tabId=tab1", nil))
	if w.Code != 200 {
		t.Fatalf("/%s = %d, want 200 whether or not the tab moved: %s", verb, w.Code, w.Body.String())
	}
	var reply historyReply
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatalf("decode /%s reply: %v", verb, err)
	}
	return reply
}

// Going back at the start of the history, or forward at its end, moves nothing
// and used to answer exactly like a real move: an agent stepping through a flow
// could not tell the two apart except by comparing URLs itself.
func TestHistoryMoveWithNowhereToGoSaysSo(t *testing.T) {
	for verb, hint := range map[string]string{"back": noEarlierHistoryHint, "forward": noLaterHistoryHint} {
		t.Run(verb, func(t *testing.T) {
			stuck := historyNav(t, false, verb)
			if stuck.Navigated || stuck.Hint != hint {
				t.Errorf("/%s at the edge = %+v, want navigated=false with %q", verb, stuck, hint)
			}
			if stuck.URL == "" {
				t.Errorf("/%s at the edge dropped the URL the tab is still on", verb)
			}
			moved := historyNav(t, true, verb)
			if !moved.Navigated || moved.Hint != "" {
				t.Errorf("a real /%s = %+v, want navigated=true and no hint", verb, moved)
			}
		})
	}
}

func TestReloadAlwaysNavigates(t *testing.T) {
	if reply := historyNav(t, false, "reload"); !reply.Navigated || reply.Hint != "" {
		t.Errorf("/reload = %+v, want navigated=true and no hint", reply)
	}
}
