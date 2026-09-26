package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/config"
)

func TestValidatePDFTemplate_RejectsActiveContent(t *testing.T) {
	tests := []string{
		`<script>alert(1)</script>`,
		`<span onclick="alert(1)">x</span>`,
		`<a href="javascript:alert(1)">x</a>`,
	}

	for _, template := range tests {
		if err := validatePDFTemplate(template); err == nil {
			t.Fatalf("validatePDFTemplate(%q) should reject active content", template)
		}
	}
}

func TestValidatePDFTemplate_AllowsPlaceholderMarkup(t *testing.T) {
	template := `<span class="pageNumber"></span> / <span class="totalPages"></span>`
	if err := validatePDFTemplate(template); err != nil {
		t.Fatalf("validatePDFTemplate() error = %v", err)
	}
}

func TestHandlePDF_InvalidTemplateRejectedBeforeTabLookup(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", `/pdf?headerTemplate=<script>alert(1)</script>`, nil)
	w := httptest.NewRecorder()
	h.HandlePDF(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleTabPDF_MissingTabID(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/tabs//pdf", nil)
	w := httptest.NewRecorder()
	h.HandleTabPDF(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestHandleTabPDF_NoTab_WithTabID(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/tabs/nonexistent/pdf", nil)
	req.SetPathValue("id", "nonexistent")
	w := httptest.NewRecorder()
	h.HandleTabPDF(w, req)
	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

func TestHandlePDF_RefusesBadNumericOptionsBeforeTabLookup(t *testing.T) {
	for _, tc := range []struct{ query, param string }{
		{"marginTop=abc", "marginTop"},
		{"marginLeft=-1", "marginLeft"},
		{"paperWidth=0", "paperWidth"},
		{"paperHeight=NaN", "paperHeight"},
		{"scale=9", "scale"},
		{"scale=0.05", "scale"},
	} {
		t.Run(tc.query, func(t *testing.T) {
			h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
			w := httptest.NewRecorder()
			h.HandlePDF(w, httptest.NewRequest("GET", "/pdf?"+tc.query, nil))
			assertBadRequestNaming(t, w, tc.param)
		})
	}

	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	w := httptest.NewRecorder()
	h.HandlePDF(w, httptest.NewRequest("GET", "/pdf?scale=2&marginTop=0&paperWidth=4", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("in-range options = %d, want the tab lookup's 404: %s", w.Code, w.Body.String())
	}
}

func TestParsePDFParams_OmittedKeepDefaults(t *testing.T) {
	got, err := parsePDFParams(url.Values{})
	want := bridge.PDFParams{PrintBackground: true, Scale: 1, PaperWidth: 8.5, PaperHeight: 11, MarginTop: 0.4, MarginBottom: 0.4, MarginLeft: 0.4, MarginRight: 0.4}
	if err != nil || got != want {
		t.Fatalf("parsePDFParams({}) = %+v, %v; want %+v", got, err, want)
	}
}

type pageRangeRejectingBridge struct{ mockBridge }

func (b *pageRangeRejectingBridge) PrintToPDF(context.Context, bridge.PDFParams) ([]byte, error) {
	return nil, errors.New("Page range exceeds page count (-32000)")
}

func TestHandlePDF_RejectedPageRangeIsBadRequest(t *testing.T) {
	h := New(&pageRangeRejectingBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	w := httptest.NewRecorder()
	h.HandlePDF(w, httptest.NewRequest("GET", "/pdf?tabId=tab1&pageRanges=5-9", nil))
	assertBadRequestNaming(t, w, "pageRanges")
}

func assertBadRequestNaming(t *testing.T, w *httptest.ResponseRecorder, param string) {
	t.Helper()
	var resp struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if w.Code != http.StatusBadRequest || resp.Code != "bad_request" || !strings.Contains(resp.Error, param) {
		t.Fatalf("status = %d body = %s, want 400 bad_request naming %s", w.Code, w.Body.String(), param)
	}
}
