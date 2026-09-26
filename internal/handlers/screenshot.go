package handlers

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/chromedp/cdproto/page"
	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/httpx"
)

type screenshotRequest struct {
	tabID          string
	output         string
	selector       string
	noAnimations   bool
	annotate       bool
	beyondViewport bool
	quality        int
	format         string // "jpeg" | "png"
	scale          float64
	raw            bool
}

func parseScreenshotRequest(r *http.Request) (screenshotRequest, error) {
	q := r.URL.Query()
	image, err := parseImageParams(q)
	if err != nil {
		return screenshotRequest{}, err
	}
	req := screenshotRequest{
		tabID:        q.Get("tabId"),
		output:       q.Get("output"),
		selector:     q.Get("selector"),
		noAnimations: q.Get("noAnimations") == "true",
		annotate:     q.Get("annotate") == "true" || q.Get("annotate") == "1",
		quality:      image.quality,
		format:       image.format,
		scale:        image.scale,
		raw:          q.Get("raw") == "true",
	}

	// beyondViewport captures the full scrollable document. selector wins
	// silently when both are set — selector already clips to an element, and
	// stacking a doc-sized clip on top would be meaningless.
	req.beyondViewport = q.Get("beyondViewport") == "true" || q.Get("beyondViewport") == "1"
	if req.selector != "" {
		req.beyondViewport = false
	}
	return req, nil
}

type imageParams struct {
	format  string
	quality int
	scale   float64
}

func (p imageParams) cdpFormat() page.CaptureScreenshotFormat {
	if p.format == "png" {
		return bridge.ScreenshotFormatPng
	}
	return bridge.ScreenshotFormatJpeg
}

// parseImageParams reads the format, quality and scale every image endpoint
// takes. Quality is accepted with png too: the CLI sends both.
func parseImageParams(q url.Values) (imageParams, error) {
	p := imageParams{format: "jpeg", quality: 80, scale: 1.0}
	switch f := q.Get("format"); f {
	case "", "jpeg", "jpg":
	case "png":
		p.format = "png"
	default:
		return p, fmt.Errorf("format must be jpeg, jpg or png (got %q)", f)
	}
	if v := q.Get("quality"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 100 {
			return p, fmt.Errorf("quality must be an integer from 0 to 100 (got %q)", v)
		}
		p.quality = n
	}
	if v := q.Get("scale"); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || !(f > 0) {
			return p, fmt.Errorf("scale must be a positive number (got %q)", v)
		}
		p.scale = bridge.ClampScale(f)
	}
	return p, nil
}

func respondBadImageParams(w http.ResponseWriter, err error) {
	httpx.ErrorCode(w, http.StatusBadRequest, "bad_request", err.Error(), false, nil)
}

// @Endpoint GET /screenshot
func (h *Handlers) HandleScreenshot(w http.ResponseWriter, r *http.Request) {
	req, err := parseScreenshotRequest(r)
	if err != nil {
		respondBadImageParams(w, err)
		return
	}
	if !h.ensureBrowserOrRespond(w, h.Config) {
		return
	}

	resolvedTabID, tCtx, cancel, ok := h.resolveBinaryReadContext(w, r, req.tabID, h.Config.ActionTimeout)
	if !ok {
		return
	}
	defer cancel()

	if req.noAnimations && !h.Config.NoAnimations {
		if err := bridge.DisableAnimationsOnce(tCtx); err != nil {
			httpx.Error(w, 500, fmt.Errorf("disable animations: %w", err))
			return
		}
	}

	if req.annotate {
		h.serveAnnotatedScreenshot(w, tCtx, resolvedTabID, req)
		return
	}

	vocabBefore := h.tabVocab(resolvedTabID)
	clip, clipErr := h.resolveScreenshotClip(tCtx, resolvedTabID, req.selector)
	h.publishVocabIfReepoched(w, resolvedTabID, vocabBefore)
	if clipErr != nil {
		// A selector that matched nothing answers like every other read verb,
		// named code included; a clip failure is still a server fault and keeps
		// the crash annotation, which is what that path exists for.
		if clipErr.status == http.StatusNotFound {
			respondSelectorFailure(w, clipErr.err)
			return
		}
		h.errorWithCrashContext(w, clipErr.status, clipErr.err)
		return
	}

	// Route through the shared bridge.CaptureScreenshot engine: it carries the
	// scale/beyondViewport clip synthesis and, when CaptureAllowActivation is
	// enabled (the default), wakes a backgrounded tab's compositor before
	// capturing; tCtx already targets the active provider's CDP session.
	cdpFormat := imageParams{format: req.format}.cdpFormat()
	buf, captureErr := bridge.CaptureScreenshot(tCtx, bridge.ScreenshotOpts{
		Format:            cdpFormat,
		Quality:           req.quality,
		Clip:              clip,
		BeyondViewport:    req.beyondViewport,
		Scale:             req.scale,
		DisableActivation: !h.Config.CaptureAllowActivation,
	})
	if captureErr != nil {
		h.errorWithCrashContext(w, 500, fmt.Errorf("screenshot: %w", captureErr))
		return
	}

	if req.output == "file" {
		h.writeScreenshotFile(w, buf, req.format)
		return
	}

	if req.raw {
		writeRawImage(w, buf, imageContentType(req.format), "screenshot write")
		return
	}

	httpx.JSON(w, 200, map[string]any{
		"format": req.format,
		"base64": base64.StdEncoding.EncodeToString(buf),
	})
}

// statusError pairs an HTTP status with the error to serialize.
type statusError struct {
	status int
	err    error
}

// resolveScreenshotClip resolves the selector (if any) to a CDP screenshot clip.
// Returns nil clip when no selector is set (full-page / beyondViewport capture).
func (h *Handlers) resolveScreenshotClip(ctx context.Context, tabID, selector string) (*bridge.ScreenshotClip, *statusError) {
	if selector == "" {
		return nil, nil
	}
	nodeID, err := h.resolveSelectorNodeID(ctx, tabID, selector)
	if err != nil {
		wrapped := frameScopedSelectorError("selector", err)
		return nil, &statusError{selectorFailureStatus(wrapped), wrapped}
	}
	clip, err := bridge.ScreenshotClipForNode(ctx, nodeID)
	if err != nil {
		return nil, &statusError{500, fmt.Errorf("selector screenshot: %w", err)}
	}
	return clip, nil
}

func (h *Handlers) serveAnnotatedScreenshot(w http.ResponseWriter, ctx context.Context, tabID string, req screenshotRequest) {
	img, items, outFormat, err := h.captureAnnotatedScreenshot(ctx, tabID, req.selector, req.format, req.quality, req.beyondViewport)
	if err != nil {
		httpx.Error(w, 500, fmt.Errorf("annotate: %w", err))
		return
	}
	h.publishTabVocab(w, tabID)
	if req.raw {
		writeRawImage(w, img, imageContentType(outFormat), "annotated screenshot write")
		return
	}
	httpx.JSON(w, 200, map[string]any{
		"format":      outFormat,
		"base64":      base64.StdEncoding.EncodeToString(img),
		"annotations": items,
	})
}

func (h *Handlers) writeScreenshotFile(w http.ResponseWriter, buf []byte, format string) {
	filePath, timestamp, err := saveBinaryToStateDir(h.Config.StateDir, "screenshots", "screenshot", imageExt(format), buf)
	if err != nil {
		httpx.Error(w, 500, fmt.Errorf("write screenshot: %w", err))
		return
	}

	httpx.JSON(w, 200, map[string]any{
		"path":      filePath,
		"size":      len(buf),
		"format":    format,
		"timestamp": timestamp,
	})
}

// @Endpoint GET /tabs/{id}/screenshot
func (h *Handlers) HandleTabScreenshot(w http.ResponseWriter, r *http.Request) {
	h.withPathTabID(w, r, h.HandleScreenshot)
}
