package cdpops

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
)

func TestNavigationLifecycleWaiterUsesMainFrameNavigation(t *testing.T) {
	w := &navigationLifecycleWaiter{
		mainFrame: "main",
		ready:     make(chan struct{}),
	}

	w.onEvent(&page.EventLifecycleEvent{FrameID: "main", Name: "DOMContentLoaded"})
	w.onEvent(&page.EventFrameNavigated{Frame: &cdp.Frame{ID: "child", ParentID: "main"}})
	w.onEvent(&page.EventLifecycleEvent{FrameID: "child", Name: "load"})
	select {
	case <-w.ready:
		t.Fatal("child-frame lifecycle marked the navigation ready")
	default:
	}

	w.onEvent(&page.EventFrameNavigated{Frame: &cdp.Frame{ID: "main"}})
	w.onEvent(&page.EventLifecycleEvent{FrameID: "main", Name: "DOMContentLoaded"})
	select {
	case <-w.ready:
	default:
		t.Fatal("main-frame DOMContentLoaded did not mark the navigation ready")
	}
}

func TestNavigationLifecycleWaiterAcceptsSameDocumentNavigation(t *testing.T) {
	w := &navigationLifecycleWaiter{
		mainFrame: "main",
		ready:     make(chan struct{}),
	}
	w.onEvent(&page.EventNavigatedWithinDocument{FrameID: "main"})

	select {
	case <-w.ready:
	default:
		t.Fatal("same-document navigation did not mark the navigation ready")
	}
}

func TestNavigationLifecycleWaiterReportsLastTargetState(t *testing.T) {
	w := &navigationLifecycleWaiter{
		mainFrame: "frame-1",
		targetID:  "target-1",
		lastEvent: "init",
		ready:     make(chan struct{}),
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := w.wait(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("wait error = %v, want context cancellation", err)
	}
	for _, detail := range []string{"target-1", "frame-1", `last lifecycle event "init"`} {
		if !strings.Contains(err.Error(), detail) {
			t.Fatalf("wait error %q does not contain %q", err, detail)
		}
	}
}

// The top frame's document response is what says whether the page that loaded is
// the page or an error page; a child frame's or a subresource's status is not.
func TestNavigationLifecycleWaiterReportsTheMainDocumentStatus(t *testing.T) {
	w := &navigationLifecycleWaiter{
		mainFrame: "main",
		ready:     make(chan struct{}),
	}

	w.onEvent(&network.EventResponseReceived{FrameID: "child", Type: network.ResourceTypeDocument, Response: &network.Response{Status: 500}})
	w.onEvent(&network.EventResponseReceived{FrameID: "main", Type: network.ResourceTypeScript, Response: &network.Response{Status: 503}})
	w.onEvent(&network.EventResponseReceived{FrameID: "main", Type: network.ResourceTypeDocument, Response: &network.Response{Status: 404}})
	w.onEvent(&page.EventFrameNavigated{Frame: &cdp.Frame{ID: "main"}})
	w.onEvent(&page.EventLifecycleEvent{FrameID: "main", Name: "DOMContentLoaded"})

	status, err := w.wait(context.Background())
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if status != 404 {
		t.Fatalf("status = %d, want the main document's 404", status)
	}
}

func TestNavigationLifecycleWaiterReportsNoStatusWithoutADocumentResponse(t *testing.T) {
	w := &navigationLifecycleWaiter{
		mainFrame: "main",
		ready:     make(chan struct{}),
	}
	w.onEvent(&page.EventNavigatedWithinDocument{FrameID: "main"})

	if status, _ := w.wait(context.Background()); status != 0 {
		t.Fatalf("status = %d, want 0 for a navigation with no document response", status)
	}
}
