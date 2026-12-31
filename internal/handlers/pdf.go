package handlers

import (
	"context"
	"encoding/base64"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/httpx"
)

var pdfQueryParams = map[string]struct{}{
	"landscape":               {},
	"preferCSSPageSize":       {},
	"displayHeaderFooter":     {},
	"generateTaggedPDF":       {},
	"generateDocumentOutline": {},
	"scale":                   {},
	"paperWidth":              {},
	"paperHeight":             {},
	"marginTop":               {},
	"marginBottom":            {},
	"marginLeft":              {},
	"marginRight":             {},
	"pageRanges":              {},
	"headerTemplate":          {},
	"footerTemplate":          {},
	"output":                  {},
	"path":                    {},
	"raw":                     {},
}

var pdfActiveTemplatePattern = regexp.MustCompile(`(?i)<\s*script\b|javascript\s*:|\bon[a-z]+\s*=`)

// HandlePDF generates a PDF of the current tab.
//
// @Endpoint GET /pdf
func (h *Handlers) HandlePDF(w http.ResponseWriter, r *http.Request) {
	headerTemplate := r.URL.Query().Get("headerTemplate")
	footerTemplate := r.URL.Query().Get("footerTemplate")
	if err := validatePDFTemplate(headerTemplate); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if err := validatePDFTemplate(footerTemplate); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}

	params, err := parsePDFParams(r.URL.Query())
	if err != nil {
		respondBadQuery(w, err)
		return
	}
	params.HeaderTemplate = headerTemplate
	params.FooterTemplate = footerTemplate

	if !h.ensureBrowserOrRespond(w, h.Config) {
		return
	}

	tabID := r.URL.Query().Get("tabId")
	output := r.URL.Query().Get("output")
	h.recordReadRequest(r, "pdf", tabID)

	_, tCtx, cancel, ok := h.resolveBinaryReadContext(w, r, tabID, h.Config.ActionTimeout)
	if !ok {
		return
	}
	defer cancel()

	// IDPI: scan page title, URL, and body text for injection patterns before
	// rendering to PDF. PDF output is opaque binary — any signal is conveyed
	// via response headers. The scan timeout is taken from IDPI config so
	// operators can tune it without recompiling.
	if h.Config.IDPI.Enabled && h.Config.IDPI.ScanContent {
		scanTimeout := time.Duration(h.Config.IDPI.ScanTimeoutSec) * time.Second
		if scanTimeout <= 0 {
			scanTimeout = 5 * time.Second
		}
		scanCtx, scanCancel := context.WithTimeout(tCtx, scanTimeout)
		defer scanCancel()
		pageTitle, _ := h.Bridge.CurrentTitle(scanCtx)
		pageURL, _ := h.Bridge.CurrentURL(scanCtx)
		var pageText string
		_ = h.Bridge.Evaluate(scanCtx, `document.body ? document.body.innerText : ""`, &pageText, bridge.EvalOpts{})
		corpus := pageTitle + "\n" + pageURL + "\n" + pageText
		scanResult := h.ContentGuard.ScanOnly(corpus)
		if scanResult.Blocked {
			httpx.Error(w, http.StatusForbidden, fmt.Errorf("idpi: %s", scanResult.BlockReason))
			return
		}
		scanResult.SetHeaders(w)
	}

	buf, err := h.Bridge.PrintToPDF(tCtx, params)
	if err != nil {
		if params.PageRanges != "" && strings.Contains(strings.ToLower(err.Error()), "page range") {
			respondBadQuery(w, fmt.Errorf("pageRanges %q: %w", params.PageRanges, err))
			return
		}
		httpx.Error(w, 500, fmt.Errorf("pdf: %w", err))
		return
	}

	if output == "file" {
		savePath := r.URL.Query().Get("path")
		if savePath == "" {
			p, _, err := saveBinaryToStateDir(h.Config.StateDir, "pdfs", "page", ".pdf", buf)
			if err != nil {
				httpx.Error(w, 500, fmt.Errorf("write pdf: %w", err))
				return
			}
			savePath = p
		} else {
			safe, err := httpx.SafeCreatePath(h.Config.StateDir, savePath)
			if err != nil {
				httpx.Error(w, 400, fmt.Errorf("invalid path: %w", err))
				return
			}
			absBase, _ := filepath.Abs(h.Config.StateDir)
			absPath, err := filepath.Abs(safe)
			if err != nil || !strings.HasPrefix(absPath, absBase+string(filepath.Separator)) {
				httpx.Error(w, 400, fmt.Errorf("invalid output path"))
				return
			}
			savePath = absPath
			if err := os.MkdirAll(filepath.Dir(savePath), 0750); err != nil {
				httpx.Error(w, 500, fmt.Errorf("create dir: %w", err))
				return
			}
			if err := os.WriteFile(savePath, buf, 0600); err != nil {
				httpx.Error(w, 500, fmt.Errorf("write pdf: %w", err))
				return
			}
		}

		httpx.JSON(w, 200, map[string]any{
			"path": savePath,
			"size": len(buf),
		})
		return
	}

	if r.URL.Query().Get("raw") == "true" {
		writeRawImage(w, buf, "application/pdf", "pdf write")
		return
	}

	httpx.JSON(w, 200, map[string]any{
		"format": "pdf",
		"base64": base64.StdEncoding.EncodeToString(buf),
	})
}

func parsePDFParams(q url.Values) (bridge.PDFParams, error) {
	params := bridge.PDFParams{
		Landscape:               q.Get("landscape") == "true",
		PrintBackground:         true,
		Scale:                   1.0,
		PaperWidth:              8.5,
		PaperHeight:             11.0,
		MarginTop:               0.4,
		MarginBottom:            0.4,
		MarginLeft:              0.4,
		MarginRight:             0.4,
		PageRanges:              q.Get("pageRanges"),
		PreferCSSPageSize:       q.Get("preferCSSPageSize") == "true",
		DisplayHeaderFooter:     q.Get("displayHeaderFooter") == "true",
		GenerateTaggedPDF:       q.Get("generateTaggedPDF") == "true",
		GenerateDocumentOutline: q.Get("generateDocumentOutline") == "true",
	}
	d := newQueryDecoder(q)
	d.Float("scale", &params.Scale)
	sizes := []struct {
		key string
		dst *float64
	}{
		{"paperWidth", &params.PaperWidth},
		{"paperHeight", &params.PaperHeight},
	}
	margins := []struct {
		key string
		dst *float64
	}{
		{"marginTop", &params.MarginTop},
		{"marginBottom", &params.MarginBottom},
		{"marginLeft", &params.MarginLeft},
		{"marginRight", &params.MarginRight},
	}
	for _, p := range append(sizes, margins...) {
		d.Float(p.key, p.dst)
	}
	if err := d.Err(); err != nil {
		return params, err
	}
	if !(params.Scale >= 0.1 && params.Scale <= 2) {
		return params, fmt.Errorf("scale must be between 0.1 and 2 (got %v)", params.Scale)
	}
	for _, p := range sizes {
		if !(*p.dst > 0) || math.IsInf(*p.dst, 1) {
			return params, fmt.Errorf("%s must be a positive number of inches (got %v)", p.key, *p.dst)
		}
	}
	for _, p := range margins {
		if !(*p.dst >= 0) || math.IsInf(*p.dst, 1) {
			return params, fmt.Errorf("%s must not be negative (got %v)", p.key, *p.dst)
		}
	}
	return params, nil
}

func validatePDFTemplate(template string) error {
	if template == "" {
		return nil
	}
	if pdfActiveTemplatePattern.MatchString(template) {
		return fmt.Errorf("invalid pdf template")
	}
	return nil
}

// HandleTabPDF generates a PDF for a tab identified by path ID.
//
// @Endpoint GET /tabs/{id}/pdf
// @Endpoint POST /tabs/{id}/pdf
func (h *Handlers) HandleTabPDF(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	provided := ""
	if r.Method == http.MethodPost {
		var body map[string]any
		if !decodeOptionalJSON(w, r, &body) {
			return
		}
		var err error
		if provided, err = bodyTabID(body); err != nil {
			httpx.Error(w, 400, err)
			return
		}
		for key, value := range body {
			if _, ok := pdfQueryParams[key]; !ok {
				continue
			}
			switch v := value.(type) {
			case string:
				q.Set(key, v)
			case bool:
				q.Set(key, strconv.FormatBool(v))
			case float64:
				q.Set(key, strconv.FormatFloat(v, 'f', -1, 64))
			default:
				httpx.Error(w, 400, fmt.Errorf("invalid %s type", key))
				return
			}
		}
	}
	tabID, ok := h.requirePathTabIDMatch(w, r, provided)
	if !ok {
		return
	}
	q.Set("tabId", tabID)

	req := r.Clone(r.Context())
	u := *r.URL
	u.RawQuery = q.Encode()
	req.URL = &u

	h.HandlePDF(w, req)
}
