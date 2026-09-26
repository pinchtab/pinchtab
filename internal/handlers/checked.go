package handlers

import (
	"context"
	"net/http"

	"github.com/pinchtab/pinchtab/internal/bridge"
)

type checkedResponse struct {
	Ref     string `json:"ref"`
	Checked bool   `json:"checked"`
	Mixed   bool   `json:"mixed,omitempty"`
}

// HandleGetChecked returns whether an element identified by a unified selector
// (ref/css/xpath/text/semantic) is checked.
//
// @Endpoint GET /checked
func (h *Handlers) HandleGetChecked(w http.ResponseWriter, r *http.Request) {
	h.serveElementInspection(w, r, "inspect.checked", func(ctx context.Context, tabID, sel string) (any, error) {
		state, err := callOnResolvedElement[bridge.CheckableState](h, ctx, tabID, sel, bridge.CheckableStateJS, nil)
		if err != nil {
			return nil, err
		}
		if err := state.Refusal(); err != nil {
			return nil, err
		}
		return checkedResponse{Ref: sel, Checked: state.State == "true", Mixed: state.State == "mixed"}, nil
	})
}

// HandleTabGetChecked returns checked state for a tab identified by path ID.
//
// @Endpoint GET /tabs/{id}/checked
func (h *Handlers) HandleTabGetChecked(w http.ResponseWriter, r *http.Request) {
	h.withPathTabID(w, r, h.HandleGetChecked)
}
