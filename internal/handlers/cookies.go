package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/pinchtab/pinchtab/internal/activity"
	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/httpx"
	"github.com/pinchtab/pinchtab/internal/routes"
)

func (h *Handlers) ensureCookiesEnabled(w http.ResponseWriter) bool {
	if h.cookiesEnabled() {
		return true
	}
	h.writeCapabilityDisabled(w, routes.CapCookies)
	return false
}

func (h *Handlers) HandleGetCookies(w http.ResponseWriter, r *http.Request) {
	if !h.ensureCookiesEnabled(w) {
		return
	}

	tabID := r.URL.Query().Get("tabId")
	url := r.URL.Query().Get("url")
	name := r.URL.Query().Get("name")

	ctx, _, ok := h.guardedTabContext(w, r, tabID, guardDomainPolicy)
	if !ok {
		return
	}

	if url != "" && !h.enforceURLDomainPolicy(w, url) {
		return
	}

	tCtx, tCancel := context.WithTimeout(ctx, 10*time.Second)
	defer tCancel()

	if url == "" {
		url, _ = h.Bridge.CurrentURL(tCtx)
	}

	cookies, err := h.Bridge.GetCookies(tCtx, []string{url})
	if err != nil {
		httpx.Error(w, 500, fmt.Errorf("get cookies: %w", err))
		return
	}

	if name != "" {
		filtered := make([]bridge.CookieData, 0)
		for _, c := range cookies {
			if c.Name == name {
				filtered = append(filtered, c)
			}
		}
		cookies = filtered
	}

	h.recordActivity(r, activity.Update{Action: "cookies.read"})

	result := make([]map[string]any, len(cookies))
	for i, c := range cookies {
		result[i] = map[string]any{
			"name":     c.Name,
			"value":    c.Value,
			"domain":   c.Domain,
			"path":     c.Path,
			"secure":   c.Secure,
			"httpOnly": c.HTTPOnly,
			"sameSite": c.SameSite,
		}
		if c.Expires > 0 {
			result[i]["expires"] = c.Expires
		}
	}

	httpx.JSON(w, 200, map[string]any{
		"url":     url,
		"cookies": result,
		"count":   len(result),
	})
}

// HandleTabGetCookies gets cookies for a tab identified by path ID.
//
// @Endpoint GET /tabs/{id}/cookies
func (h *Handlers) HandleTabGetCookies(w http.ResponseWriter, r *http.Request) {
	h.withPathTabID(w, r, h.HandleGetCookies)
}

type cookieRequest struct {
	TabID   string             `json:"tabId"`
	URL     string             `json:"url"`
	Cookies []cookieSetRequest `json:"cookies"`
}

type cookieSetRequest struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	Domain   string  `json:"domain"`
	Path     string  `json:"path"`
	Secure   bool    `json:"secure"`
	HTTPOnly bool    `json:"httpOnly"`
	SameSite string  `json:"sameSite"`
	Expires  float64 `json:"expires"`
}

// HandleClearCookies clears all browser cookies, or deletes one when ?name= is given.
//
// @Endpoint DELETE /cookies
func (h *Handlers) HandleClearCookies(w http.ResponseWriter, r *http.Request) {
	if !h.ensureCookiesEnabled(w) {
		return
	}
	h.clearOrDeleteCookies(w, r, r.URL.Query().Get("tabId"))
}

type cookieSelector struct {
	name, url, domain, path string
}

func readCookieSelector(w http.ResponseWriter, r *http.Request) (cookieSelector, bool) {
	q := r.URL.Query()
	sel := cookieSelector{name: q.Get("name"), url: q.Get("url"), domain: q.Get("domain"), path: q.Get("path")}
	if q.Has("name") && sel.name == "" {
		httpx.Error(w, 400, fmt.Errorf("name is blank; give the cookie's name, or omit name to clear every cookie"))
		return sel, false
	}
	if sel.name == "" && (sel.url != "" || sel.domain != "" || sel.path != "") {
		httpx.Error(w, 400, fmt.Errorf("url, domain and path select one cookie and need name; omit them all to clear every cookie"))
		return sel, false
	}
	return sel, true
}

func (h *Handlers) clearOrDeleteCookies(w http.ResponseWriter, r *http.Request, tabID string) {
	sel, ok := readCookieSelector(w, r)
	if !ok {
		return
	}
	if err := h.ensureBrowser(h.Config); err != nil {
		httpx.Error(w, http.StatusServiceUnavailable, err)
		return
	}
	if sel.name != "" {
		h.deleteCookie(w, r, tabID, sel)
		return
	}
	h.clearCookies(w, r)
}

func (h *Handlers) deleteCookie(w http.ResponseWriter, r *http.Request, tabID string, sel cookieSelector) {
	ctx, tabID, ok := h.guardedTabContext(w, r, tabID, guardDomainPolicy)
	if !ok {
		return
	}
	if sel.url != "" && !h.enforceURLDomainPolicy(w, sel.url) {
		return
	}
	tCtx, tCancel := context.WithTimeout(ctx, 10*time.Second)
	defer tCancel()
	if err := h.Bridge.DeleteCookie(tCtx, sel.name, sel.url, sel.domain, sel.path); err != nil {
		if h.writeBridgeUnavailable(w, err) {
			return
		}
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("delete cookie: %w", err))
		return
	}
	h.recordActivity(r, activity.Update{Action: "cookies.delete", TabID: tabID, Ref: sel.name})
	httpx.JSON(w, http.StatusOK, map[string]any{"status": "deleted", "name": sel.name})
}

func (h *Handlers) clearCookies(w http.ResponseWriter, r *http.Request) {
	ctx := h.Bridge.BrowserContext()
	if err := h.Bridge.ClearCookies(ctx); err != nil {
		if h.writeBridgeUnavailable(w, err) {
			return
		}
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("clear cookies: %w", err))
		return
	}

	h.recordActivity(r, activity.Update{Action: "cookies.clear"})

	httpx.JSON(w, http.StatusOK, map[string]any{"status": "cleared"})
}

// HandleTabClearCookies without ?name= clears EVERY cookie in the browser, for
// every origin: the tab id addresses the route and is verified to exist, it does
// not scope the wipe. With ?name= it deletes that one cookie, defaulting the URL
// to this tab's page.
//
// @Endpoint DELETE /tabs/{id}/cookies
func (h *Handlers) HandleTabClearCookies(w http.ResponseWriter, r *http.Request) {
	tabID, ok := requirePathTabID(w, r)
	if !ok {
		return
	}

	if !h.ensureCookiesEnabled(w) {
		return
	}

	if _, _, err := h.tabContext(r, tabID); err != nil {
		WriteTabContextError(w, err, 404)
		return
	}

	h.clearOrDeleteCookies(w, r, tabID)
}

func (h *Handlers) HandleSetCookies(w http.ResponseWriter, r *http.Request) {
	if !h.ensureCookiesEnabled(w) {
		return
	}

	var req cookieRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodySize)).Decode(&req); err != nil {
		httpx.Error(w, 400, fmt.Errorf("decode: %w", err))
		return
	}

	if len(req.Cookies) == 0 {
		httpx.Error(w, 400, fmt.Errorf("cookies array is empty"))
		return
	}

	// A cookie with no name cannot be set at all, and skipping it silently is how
	// this endpoint used to report a no-op: an empty value is now honoured, since
	// blanking a cookie without deleting it is a legitimate operation and CDP
	// accepts it, so the only unsettable cookie is a nameless one. Refusing here
	// keeps every counted cookie one the browser was actually asked to store.
	for i, cookie := range req.Cookies {
		if cookie.Name == "" {
			httpx.Error(w, 400, fmt.Errorf("cookies[%d] has no name; a cookie without a name cannot be set", i))
			return
		}
		if cookie.SameSite != "" {
			if _, err := bridge.CookieSameSite(cookie.SameSite); err != nil {
				httpx.Error(w, 400, fmt.Errorf("cookies[%d]: %w", i, err))
				return
			}
		}
	}

	ctx, _, ok := h.guardedTabContext(w, r, req.TabID, guardDomainPolicy|guardHandoffPause)
	if !ok {
		return
	}

	tCtx, tCancel := context.WithTimeout(ctx, 10*time.Second)
	defer tCancel()

	// The tab's current URL is the default target, the same way HandleGetCookies
	// reads it: a caller driving one tab already said which page it means, and
	// making it restate the URL is what kept session injection off the CLI.
	if req.URL == "" {
		req.URL, _ = h.Bridge.CurrentURL(tCtx)
	}
	if req.URL == "" {
		respondMissingParameter(w, missingParameter("url").withHint("the tab has no current URL to default to"))
		return
	}

	if !h.enforceURLDomainPolicy(w, req.URL) {
		return
	}

	target, err := url.Parse(req.URL)
	if err != nil {
		httpx.Error(w, 400, fmt.Errorf("url: %w", err))
		return
	}

	successCount := 0
	// The reason each cookie was refused, not just how many were: a domain mismatch, an
	// invalid SameSite and Secure-on-http are the same count and different remedies, and a
	// caller that only learns the count cannot tell a malformed request from a retryable
	// one. Reported per index so a multi-cookie request says WHICH.
	failures := []map[string]any{}
	for i, cookie := range req.Cookies {
		err := h.setCookieAndConfirm(tCtx, target, cookie)
		if err == nil {
			successCount++
			continue
		}
		failures = append(failures, map[string]any{
			"index": i,
			"name":  cookie.Name,
			"error": err.Error(),
		})
	}

	h.recordActivity(r, activity.Update{Action: "cookies.write"})

	result := map[string]any{
		"set":    successCount,
		"failed": len(req.Cookies) - successCount,
		"total":  len(req.Cookies),
	}
	if len(failures) > 0 {
		result["failures"] = failures
	}
	httpx.JSON(w, 200, result)
}

// HandleTabSetCookies sets cookies for a tab identified by path ID.
//
// @Endpoint POST /tabs/{id}/cookies
func (h *Handlers) HandleTabSetCookies(w http.ResponseWriter, r *http.Request) {
	// Path id is canonical; reject a conflicting body tabId and forward to the
	// root handler, which re-decodes the cookieRequest.
	h.withPathTabIDBody(w, r, h.HandleSetCookies)
}

// Network.setCookie answers success for a cookie the browser then drops (a
// sameSite=None cookie without Secure, a domain the URL is not under), so the only
// proof of a set is reading the cookie back. The probe URL is the one the cookie
// itself applies to, so a path or domain narrower or wider than the tab's URL is
// found rather than filtered out.
func (h *Handlers) setCookieAndConfirm(ctx context.Context, target *url.URL, cookie cookieSetRequest) error {
	if err := h.Bridge.SetCookie(ctx, bridge.SetCookieParams{
		Name:     cookie.Name,
		Value:    cookie.Value,
		URL:      target.String(),
		Domain:   cookie.Domain,
		Path:     cookie.Path,
		Secure:   cookie.Secure,
		HTTPOnly: cookie.HTTPOnly,
		SameSite: cookie.SameSite,
		Expires:  cookie.Expires,
	}); err != nil {
		return err
	}
	want := expectedStoredCookie(target, cookie)
	stored, err := h.Bridge.GetCookies(ctx, []string{want.probeURL})
	if err != nil {
		return fmt.Errorf("read back after set: %w", err)
	}
	if expiresInThePast(cookie) {
		return want.confirmRemoved(stored)
	}
	return want.confirmStored(stored)
}

// Setting a cookie with a past expiry is how one cookie is removed, since
// DELETE /cookies clears them all: the browser drops it on set, so success is
// its absence on read-back.
func expiresInThePast(cookie cookieSetRequest) bool {
	return cookie.Expires > 0 && cookie.Expires < float64(time.Now().Unix())
}

type storedCookieExpectation struct {
	name, value, domain, path, probeURL string
}

func (e storedCookieExpectation) confirmStored(stored []bridge.CookieData) error {
	for _, c := range stored {
		if e.matches(c) {
			return nil
		}
	}
	return fmt.Errorf("the browser did not store cookie %q for domain %s path %s (a sameSite=None cookie needs secure; the domain must cover the url)", e.name, e.domain, e.path)
}

func (e storedCookieExpectation) confirmRemoved(stored []bridge.CookieData) error {
	for _, c := range stored {
		if e.sameSlot(c) {
			return fmt.Errorf("the browser still holds cookie %q for domain %s path %s after a set that expired it", e.name, e.domain, e.path)
		}
	}
	return nil
}

func (e storedCookieExpectation) sameSlot(c bridge.CookieData) bool {
	return c.Name == e.name && strings.TrimPrefix(c.Domain, ".") == e.domain && c.Path == e.path
}

func expectedStoredCookie(target *url.URL, cookie cookieSetRequest) storedCookieExpectation {
	domain := strings.TrimPrefix(cookie.Domain, ".")
	if domain == "" {
		domain = target.Hostname()
	}
	path := cookie.Path
	if path == "" {
		path = cookieDefaultPath(target.Path)
	}
	scheme := target.Scheme
	if cookie.Secure {
		scheme = "https"
	}
	return storedCookieExpectation{
		name:     cookie.Name,
		value:    cookie.Value,
		domain:   domain,
		path:     path,
		probeURL: scheme + "://" + domain + path,
	}
}

func (e storedCookieExpectation) matches(c bridge.CookieData) bool {
	return e.sameSlot(c) && c.Value == e.value
}

// RFC 6265 §5.1.4: the default path is the request path up to its last slash.
func cookieDefaultPath(requestPath string) string {
	if !strings.HasPrefix(requestPath, "/") || strings.Count(requestPath, "/") == 1 {
		return "/"
	}
	return requestPath[:strings.LastIndex(requestPath, "/")]
}
