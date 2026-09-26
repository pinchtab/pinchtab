package bridge

import (
	"context"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/chromedp"
	"github.com/pinchtab/pinchtab/internal/selector"
)

func (b *Bridge) SetFileInputFiles(ctx context.Context, backendNodeID int64, paths []string) error {
	return chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		return dom.SetFileInputFiles(paths).WithBackendNodeID(cdp.BackendNodeID(backendNodeID)).Do(ctx)
	}))
}

func (b *Bridge) ResolveSelectorToNodeID(ctx context.Context, raw string, refCache *RefCache, frameID string) (int64, error) {
	return ResolveUnifiedSelectorInFrame(ctx, selector.Parse(raw), refCache, frameID)
}

type FileInputState struct {
	Multiple bool `json:"multiple"`
	Files    int  `json:"files"`
}

type nodeFunctionCaller interface {
	CallFunctionOnNode(ctx context.Context, backendNodeID int64, functionDecl string, args []map[string]any, result any) error
}

const fileInputStateJS = `function() {
	return { multiple: !!this.multiple, files: this.files ? this.files.length : 0 };
}`

func ReadFileInputState(ctx context.Context, caller nodeFunctionCaller, backendNodeID int64) (FileInputState, error) {
	var state FileInputState
	err := caller.CallFunctionOnNode(ctx, backendNodeID, fileInputStateJS, nil, &state)
	return state, err
}
