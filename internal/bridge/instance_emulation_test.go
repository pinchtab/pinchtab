package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
	"github.com/pinchtab/pinchtab/internal/config"
)

func TestInstanceEmulationMergeKeepsUntouchedSettingsAndAccumulatesMedia(t *testing.T) {
	var e InstanceEmulation
	e = e.merge(InstanceEmulation{Viewport: &ViewportParams{Width: 360, Height: 700}})
	e = e.merge(InstanceEmulation{Media: map[string]string{"prefers-color-scheme": "dark"}})
	e = e.merge(InstanceEmulation{Media: map[string]string{"prefers-reduced-motion": "reduce"}})
	e = e.merge(InstanceEmulation{Headers: map[string]string{"X-A": "1"}})
	e = e.merge(InstanceEmulation{Headers: map[string]string{"X-B": "2"}})

	if e.Viewport == nil || e.Viewport.Width != 360 {
		t.Fatalf("viewport lost by later changes: %+v", e.Viewport)
	}
	if len(e.Media) != 2 || e.Media["prefers-color-scheme"] != "dark" || e.Media["prefers-reduced-motion"] != "reduce" {
		t.Fatalf("media features must accumulate, got %v", e.Media)
	}
	if len(e.Headers) != 1 || e.Headers["X-B"] != "2" {
		t.Fatalf("headers must replace like setExtraHTTPHeaders, got %v", e.Headers)
	}
}

func TestMediaFeaturesKeepReducedMotionWhenAnimationsAreOff(t *testing.T) {
	b := &Bridge{Config: &config.RuntimeConfig{NoAnimations: true}}
	got := featureMap(b.mediaFeatures(map[string]string{"prefers-color-scheme": "dark"}))
	if got["prefers-color-scheme"] != "dark" || got["prefers-reduced-motion"] != "reduce" {
		t.Fatalf("color scheme on a no-animations instance dropped reduced motion: %v", got)
	}
	got = featureMap(b.mediaFeatures(map[string]string{"prefers-reduced-motion": "no-preference"}))
	if got["prefers-reduced-motion"] != "no-preference" {
		t.Fatalf("an explicit reduced-motion value must win: %v", got)
	}
	b.Config.NoAnimations = false
	if got = featureMap(b.mediaFeatures(map[string]string{"prefers-color-scheme": "dark"})); len(got) != 1 {
		t.Fatalf("animations on must add nothing: %v", got)
	}
}

func TestNewTabReceivesInstanceEmulation(t *testing.T) {
	cdpServer := newRecordingCDP(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	allocCtx, allocCancel := chromedp.NewRemoteAllocator(ctx, cdpServer.wsURL, chromedp.NoModifyURL)
	defer allocCancel()
	browserCtx, browserCancel := chromedp.NewContext(allocCtx, chromedp.WithTargetID(target.ID("existing-tab")))
	defer browserCancel()
	if err := chromedp.Run(browserCtx); err != nil {
		t.Fatalf("initialize browser context: %v", err)
	}

	b := &Bridge{Config: &config.RuntimeConfig{}}
	for _, change := range []InstanceEmulation{
		{Viewport: &ViewportParams{Width: 360, Height: 700, DeviceScaleFactor: 3, Mobile: true}},
		{Media: map[string]string{"prefers-color-scheme": "dark"}},
		{Media: map[string]string{"prefers-reduced-motion": "reduce"}},
	} {
		if err := b.SetInstanceEmulation(browserCtx, change); err != nil {
			t.Fatalf("SetInstanceEmulation: %v", err)
		}
	}
	cdpServer.reset()

	tm := NewTabManager(browserCtx, nil, nil, nil, func(ctx context.Context, _ string) error {
		return b.applyInstanceEmulation(ctx)
	})
	_, _, tabCancel, err := tm.CreateTab("about:blank")
	if err != nil {
		t.Fatalf("CreateTab: %v", err)
	}
	defer tabCancel()

	var metrics struct {
		Width             int64   `json:"width"`
		Height            int64   `json:"height"`
		DeviceScaleFactor float64 `json:"deviceScaleFactor"`
		Mobile            bool    `json:"mobile"`
	}
	if err := json.Unmarshal(cdpServer.last("Emulation.setDeviceMetricsOverride"), &metrics); err != nil {
		t.Fatalf("new tab got no device metrics override: %v", err)
	}
	if metrics.Width != 360 || metrics.Height != 700 || metrics.DeviceScaleFactor != 3 || !metrics.Mobile {
		t.Fatalf("new tab metrics = %+v, want 360x700 dpr 3 mobile", metrics)
	}
	var media struct {
		Features []struct{ Name, Value string } `json:"features"`
	}
	if err := json.Unmarshal(cdpServer.last("Emulation.setEmulatedMedia"), &media); err != nil {
		t.Fatalf("new tab got no media emulation: %v", err)
	}
	if len(media.Features) != 2 {
		t.Fatalf("new tab media = %+v, want both features in one call", media.Features)
	}
}

func featureMap(features []*emulation.MediaFeature) map[string]string {
	out := map[string]string{}
	for _, f := range features {
		out[f.Name] = f.Value
	}
	return out
}

type recordingCDP struct {
	wsURL string
	mu    sync.Mutex
	calls map[string][]json.RawMessage
}

func (r *recordingCDP) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = map[string][]json.RawMessage{}
}

func (r *recordingCDP) last(method string) json.RawMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	calls := r.calls[method]
	if len(calls) == 0 {
		return nil
	}
	return calls[len(calls)-1]
}

func newRecordingCDP(t *testing.T) *recordingCDP {
	t.Helper()
	rec := &recordingCDP{calls: map[string][]json.RawMessage{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, _, err := ws.UpgradeHTTP(r, w)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		for {
			payload, op, err := wsutil.ReadClientData(conn)
			if err != nil {
				return
			}
			if op != ws.OpText {
				continue
			}
			var command struct {
				ID        int64           `json:"id"`
				Method    string          `json:"method"`
				Params    json.RawMessage `json:"params"`
				SessionID string          `json:"sessionId,omitempty"`
			}
			if json.Unmarshal(payload, &command) != nil {
				return
			}
			rec.mu.Lock()
			rec.calls[command.Method] = append(rec.calls[command.Method], append(json.RawMessage(nil), command.Params...))
			rec.mu.Unlock()

			result := `{}`
			switch command.Method {
			case "Target.attachToTarget":
				result = `{"sessionId":"session-existing"}`
			case "Runtime.evaluate":
				result = `{"result":{"type":"object","className":"Window"}}`
			case "Page.getFrameTree":
				result = `{"frameTree":{"frame":{"id":"frame-existing","url":"about:blank"}}}`
			case "DOM.getDocument":
				result = `{"root":{"nodeId":1,"backendNodeId":1,"nodeType":9,"nodeName":"#document","localName":"","nodeValue":""}}`
			case "Target.createTarget":
				result = `{"targetId":"created-tab"}`
			}
			response := fmt.Sprintf(`{"id":%d,"result":%s`, command.ID, result)
			if command.SessionID != "" {
				response += fmt.Sprintf(`,"sessionId":%q`, command.SessionID)
			}
			if wsutil.WriteServerMessage(conn, ws.OpText, []byte(response+`}`)) != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)
	rec.wsURL = "ws" + strings.TrimPrefix(server.URL, "http") + "/devtools/browser/test"
	return rec
}
