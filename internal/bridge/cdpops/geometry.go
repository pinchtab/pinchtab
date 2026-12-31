package cdpops

import (
	"context"
	"fmt"
	"strings"

	"github.com/chromedp/chromedp"
)

func ScrollIntoViewIfNeeded(ctx context.Context, nodeID int64) error {
	if err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		return chromedp.FromContext(ctx).Target.Execute(ctx, "DOM.scrollIntoViewIfNeeded", map[string]any{"backendNodeId": nodeID}, nil)
	})); err != nil {
		if strings.Contains(err.Error(), "does not have a layout object") {
			return &ElementStateError{State: ElementNotVisible, Reason: "element is not rendered (hidden by display:none or detached from the page)"}
		}
		return fmt.Errorf("scroll into view: %w", MarkDetachedNode(err))
	}
	return nil
}
