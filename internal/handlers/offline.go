package handlers

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/pinchtab/pinchtab/internal/activity"
	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/httpx"
)

type offlineRequest struct {
	TabID              string  `json:"tabId"`
	Offline            bool    `json:"offline"`
	Latency            float64 `json:"latency"`
	DownloadThroughput float64 `json:"downloadThroughput"`
	UploadThroughput   float64 `json:"uploadThroughput"`
}

// HandleSetOffline enables or disables network offline emulation via CDP.
// POST /emulation/offline
func (h *Handlers) HandleSetOffline(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeJSONBody[offlineRequest](w, r)
	if !ok {
		return
	}

	h.setOffline(w, r, req)
}

// HandleTabSetOffline enables or disables network offline emulation for a specific tab.
// POST /tabs/{id}/emulation/offline
func (h *Handlers) HandleTabSetOffline(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeJSONBody[offlineRequest](w, r)
	if !ok {
		return
	}
	tabID, ok := h.requirePathTabIDMatch(w, r, req.TabID)
	if !ok {
		return
	}
	req.TabID = tabID

	h.setOffline(w, r, req)
}

func (h *Handlers) setOffline(w http.ResponseWriter, r *http.Request, req offlineRequest) {
	// Apply defaults for throughput: -1 means no throttling.
	if req.DownloadThroughput == 0 {
		req.DownloadThroughput = -1
	}
	if req.UploadThroughput == 0 {
		req.UploadThroughput = -1
	}

	ctx, resolvedTabID, ok := h.guardedTabContext(w, r, req.TabID, guardDialogBlocked|guardDomainPolicy|guardHandoffPause)
	if !ok {
		return
	}

	tCtx, tCancel := context.WithTimeout(ctx, 5*time.Second)
	defer tCancel()

	conditions := bridge.NetworkConditions{
		Offline:            req.Offline,
		Latency:            req.Latency,
		DownloadThroughput: req.DownloadThroughput,
		UploadThroughput:   req.UploadThroughput,
	}
	var err error
	if req.TabID == "" {
		err = h.Bridge.SetInstanceEmulation(tCtx, bridge.InstanceEmulation{Network: &conditions})
	} else {
		err = h.Bridge.SetNetworkConditions(tCtx, conditions)
	}
	if err != nil {
		httpx.Error(w, 500, fmt.Errorf("CDP network offline emulation: %w", err))
		return
	}

	h.recordActivity(r, activity.Update{Action: "emulation.offline", TabID: resolvedTabID})

	status := "online"
	if req.Offline {
		status = "offline"
	}

	httpx.JSON(w, 200, map[string]any{
		"offline": req.Offline,
		"status":  status,
	})
}
