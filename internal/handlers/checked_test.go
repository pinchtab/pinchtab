package handlers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pinchtab/pinchtab/internal/bridge"
	bridgecdpops "github.com/pinchtab/pinchtab/internal/bridge/cdpops"
	"github.com/pinchtab/pinchtab/internal/config"
	"github.com/pinchtab/pinchtab/internal/testbrowser"
)

func TestHandleGetChecked_MissingRef(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/checked", nil)
	w := httptest.NewRecorder()
	h.HandleGetChecked(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "ref") {
		t.Fatalf("expected error about ref, got %s", w.Body.String())
	}
}

func TestHandleGetChecked_NoTab(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/checked?ref=e5", nil)
	w := httptest.NewRecorder()
	h.HandleGetChecked(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleGetChecked_NoSnapshotCache(t *testing.T) {
	mb := &checkedMockBridge{refCache: nil}
	h := New(mb, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/checked?ref=e5", nil)
	w := httptest.NewRecorder()
	h.HandleGetChecked(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "not found") {
		t.Fatalf("expected not-found error, got %s", w.Body.String())
	}
}

func TestHandleGetChecked_RefNotFound(t *testing.T) {
	mb := &checkedMockBridge{
		refCache: &bridge.RefCache{
			Refs:    map[string]int64{"e1": 100},
			Targets: map[string]bridge.RefTarget{"e1": {BackendNodeID: 100}},
		},
	}
	h := New(mb, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/checked?ref=e99", nil)
	w := httptest.NewRecorder()
	h.HandleGetChecked(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "e99") {
		t.Fatalf("expected not-found error mentioning e99, got %s", w.Body.String())
	}
}

func TestHandleTabGetChecked_MissingTabID(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/tabs//checked?ref=e5", nil)
	w := httptest.NewRecorder()
	h.HandleTabGetChecked(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleTabGetChecked_ForwardsTabID(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/tabs/tab_abc/checked?ref=e5", nil)
	req.SetPathValue("id", "tab_abc")
	w := httptest.NewRecorder()
	h.HandleTabGetChecked(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCheckedRoutesRegistered(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux, nil)

	paths := []string{"/checked?ref=e1", "/tabs/tab1/checked?ref=e1"}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest("GET", path, nil)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code == http.StatusNotFound && strings.Contains(w.Body.String(), "404 page not found") {
				t.Fatalf("route %s not registered", path)
			}
		})
	}
}

// checkedMockBridge extends mockBridge with GetRefCache support.
type checkedMockBridge struct {
	mockBridge
	refCache *bridge.RefCache
}

func (m *checkedMockBridge) GetRefCache(tabID string) *bridge.RefCache {
	return m.refCache
}

const checkedFixtureHTML = `<input id="text" value="hello">
<input id="box" type="checkbox" checked>
<input id="radio" type="radio" name="r">
<div id="switch" role="switch" aria-checked="true">Wi-Fi</div>
<div id="mixed" role="checkbox" aria-checked="mixed">Select all</div>
<div id="menu" role="menuitemcheckbox" aria-checked="false">Bold</div>
<div id="bare" role="switch">No state</div>`

func checkedFixtureHandlers(t *testing.T) *Handlers {
	t.Helper()
	ctx, cancel := context.WithTimeout(testbrowser.Context(t), 30*time.Second)
	t.Cleanup(cancel)
	dataURL := "data:text/html;base64," + base64.StdEncoding.EncodeToString([]byte(checkedFixtureHTML))
	if err := chromedp.Run(ctx, chromedp.Navigate(dataURL), chromedp.WaitReady("#bare", chromedp.ByID)); err != nil {
		t.Fatal(err)
	}
	cfg := &config.RuntimeConfig{ActionTimeout: 5 * time.Second, DefaultBrowser: config.BrowserChrome, StateDir: t.TempDir()}
	b := bridge.New(context.Background(), ctx, cfg)
	b.RegisterTab("tab-checked", ctx)
	return New(b, cfg, nil, nil, nil)
}

func TestHandleGetCheckedClassifiesThroughTheSharedCheckableDefinition(t *testing.T) {
	h := checkedFixtureHandlers(t)
	for _, tc := range []struct {
		selector string
		status   int
		want     string
	}{
		{"#text", http.StatusUnprocessableEntity, `"code":"not_checkable"`},
		{"#bare", http.StatusUnprocessableEntity, `"code":"not_checkable"`},
		{"#box", http.StatusOK, `"checked":true}`},
		{"#radio", http.StatusOK, `"checked":false}`},
		{"#switch", http.StatusOK, `"checked":true}`},
		{"#mixed", http.StatusOK, `"checked":false,"mixed":true}`},
		{"#menu", http.StatusOK, `"checked":false}`},
	} {
		t.Run(tc.selector, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/tabs/tab-checked/checked?selector="+url.QueryEscape(tc.selector), nil)
			req.SetPathValue("id", "tab-checked")
			w := httptest.NewRecorder()
			h.HandleTabGetChecked(w, req)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.want) {
				t.Fatalf("status %d body %s, want %d with %s", w.Code, w.Body.String(), tc.status, tc.want)
			}
		})
	}
}

func TestAnElementStateAnswersAlikeOnActionsAndReadVerbs(t *testing.T) {
	h := New(classifierBridge(nil), &config.RuntimeConfig{ActionTimeout: time.Second}, nil, nil, nil)
	for _, state := range []bridgecdpops.ElementState{
		bridgecdpops.ElementNotVisible, bridgecdpops.ElementNotEditable, bridgecdpops.ElementNotCheckable,
	} {
		for _, target := range []struct {
			requested string
			action    bridge.ActionRequest
		}{
			{"#x", bridge.ActionRequest{RequestedSelector: "#x"}},
			{"e0", bridge.ActionRequest{Ref: "e0"}},
		} {
			t.Run(string(state)+"/"+target.requested, func(t *testing.T) {
				stateErr := &bridgecdpops.ElementStateError{State: state, Element: "input#x", Reason: "refused"}

				action := httptest.NewRecorder()
				h.classifyActionError(stateErr, target.action, "tab1", nil, false).write(action)
				read := httptest.NewRecorder()
				h.respondResolutionFailureFor(read, selectorFailureStatus(stateErr), stateErr, target.requested)

				type reply struct {
					Code      string         `json:"code"`
					Retryable bool           `json:"retryable"`
					Details   map[string]any `json:"details"`
				}
				var fromAction, fromRead reply
				if err := json.Unmarshal(action.Body.Bytes(), &fromAction); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(read.Body.Bytes(), &fromRead); err != nil {
					t.Fatal(err)
				}
				if action.Code != read.Code || !reflect.DeepEqual(fromAction, fromRead) {
					t.Fatalf("action %d %+v, read verb %d %+v: one state must answer alike", action.Code, fromAction, read.Code, fromRead)
				}
				wantWait := `pinchtab wait "` + target.requested + `"`
				if hint, _ := fromRead.Details["hint"].(string); state == bridgecdpops.ElementNotVisible && !strings.Contains(hint, wantWait) {
					t.Fatalf("hint %q does not name %s", hint, wantWait)
				}
			})
		}
	}
}
