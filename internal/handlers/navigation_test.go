package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/config"
	"github.com/pinchtab/pinchtab/internal/navguard"
	"github.com/pinchtab/pinchtab/internal/netguard"
)

func stubNavigateHostResolution(t *testing.T, fn func(context.Context, string, string) ([]net.IP, error)) {
	t.Helper()
	old := netguard.ResolveHostIPs
	netguard.ResolveHostIPs = fn
	t.Cleanup(func() {
		netguard.ResolveHostIPs = old
	})
}

func TestHandleNavigate_InvalidJSON(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/navigate", bytes.NewReader([]byte(`not json`)))
	w := httptest.NewRecorder()
	h.HandleNavigate(w, req)
	if w.Code != 400 {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestHandleNavigateWithoutAURLAnswersMissingParameter(t *testing.T) {
	m := &mockBridge{}
	h := New(m, &config.RuntimeConfig{}, nil, nil, nil)
	for _, req := range []*http.Request{
		httptest.NewRequest("POST", "/navigate", bytes.NewReader([]byte(`{}`))),
		httptest.NewRequest("POST", "/navigate", bytes.NewReader([]byte(`{"url":"  "}`))),
		httptest.NewRequest("GET", "/navigate", nil),
	} {
		w := httptest.NewRecorder()
		h.HandleNavigate(w, req)
		var body struct {
			Code    string            `json:"code"`
			Details map[string]string `json:"details"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if w.Code != 400 || body.Code != CodeMissingParameter || body.Details["parameter"] != "url" {
			t.Fatalf("%s without url = %d %s, want 400 missing_parameter naming url", req.Method, w.Code, w.Body.String())
		}
	}
	if m.ensureBrowserCall != 0 {
		t.Fatalf("EnsureBrowser ran %d times before the url was checked", m.ensureBrowserCall)
	}

	w := httptest.NewRecorder()
	h.HandleNavigate(w, httptest.NewRequest("POST", "/navigate", bytes.NewReader([]byte(`{"url":"ftp://example.com"}`))))
	if w.Code != 400 || strings.Contains(w.Body.String(), CodeMissingParameter) {
		t.Fatalf("unsupported scheme = %d %s, want its own 400", w.Code, w.Body.String())
	}
}

func TestHandleNavigate_EnsureBrowserFailureStopsBeforeCreateTab(t *testing.T) {
	m := &mockBridge{ensureBrowserErr: fmt.Errorf("bridge init failed")}
	h := New(m, &config.RuntimeConfig{}, nil, nil, nil)

	req := httptest.NewRequest("POST", "/navigate", bytes.NewReader([]byte(`{"url":"about:blank"}`)))
	w := httptest.NewRecorder()
	h.HandleNavigate(w, req)

	if w.Code != 500 {
		t.Fatalf("expected 500, got %d: %s", w.Code, w.Body.String())
	}
	if m.ensureBrowserCall != 1 {
		t.Fatalf("expected EnsureBrowser to be called once, got %d", m.ensureBrowserCall)
	}
	if len(m.createTabURLs) != 0 {
		t.Fatalf("CreateTab should not be called when EnsureBrowser fails, got %v", m.createTabURLs)
	}
	if !strings.Contains(w.Body.String(), "browser initialization") {
		t.Fatalf("expected browser initialization error, got %s", w.Body.String())
	}
}

func TestHandleTab_EnsureBrowserFailureStopsBeforeCreateTab(t *testing.T) {
	m := &mockBridge{ensureBrowserErr: fmt.Errorf("bridge init failed")}
	h := New(m, &config.RuntimeConfig{}, nil, nil, nil)

	req := httptest.NewRequest("POST", "/tab", bytes.NewReader([]byte(`{"action":"new","url":"about:blank"}`)))
	w := httptest.NewRecorder()
	h.HandleTab(w, req)

	if w.Code != 500 {
		t.Fatalf("expected 500, got %d: %s", w.Code, w.Body.String())
	}
	if m.ensureBrowserCall != 1 {
		t.Fatalf("expected EnsureBrowser to be called once, got %d", m.ensureBrowserCall)
	}
	if len(m.createTabURLs) != 0 {
		t.Fatalf("CreateTab should not be called when EnsureBrowser fails, got %v", m.createTabURLs)
	}
	if !strings.Contains(w.Body.String(), "browser initialization") {
		t.Fatalf("expected browser initialization error, got %s", w.Body.String())
	}
}

func TestValidateNavigateURL_RejectsUnsupportedSchemes(t *testing.T) {
	for _, rawURL := range []string{
		"javascript:alert(1)",
		"file:///etc/passwd",
		"chrome://settings",
		"data:text/html,hello",
	} {
		if err := validateNavigateURL(rawURL, false); err == nil {
			t.Fatalf("validateNavigateURL(%q) should reject unsupported schemes", rawURL)
		}
	}
}

func TestValidateNavigateURL_GatesFileScheme(t *testing.T) {
	const fileURL = "file:///tmp/pinchtab.html"
	if err := validateNavigateURL(fileURL, false); err == nil {
		t.Fatal("validateNavigateURL(file, false) should reject file:// when not opted in")
	}
	if err := validateNavigateURL(fileURL, true); err != nil {
		t.Fatalf("validateNavigateURL(file, true) error = %v", err)
	}
	// The opt-in is scoped to file:// only; other schemes stay rejected.
	for _, rawURL := range []string{"javascript:alert(1)", "chrome://settings", "data:text/html,hello"} {
		if err := validateNavigateURL(rawURL, true); err == nil {
			t.Fatalf("validateNavigateURL(%q, true) should still reject", rawURL)
		}
	}
}

func TestValidateNavigateTarget_AllowsLocalHosts(t *testing.T) {
	for _, rawURL := range []string{
		"http://localhost:9867",
		"http://127.0.0.1:8080",
		"http://[::1]:9222",
		"http://foo.localhost:3000",
		"about:blank",
	} {
		target, err := validateNavigateTarget(rawURL, false, nil)
		if err != nil {
			t.Fatalf("validateNavigateTarget(%q) error = %v", rawURL, err)
		}
		if target == nil || !target.AllowInternal {
			t.Fatalf("validateNavigateTarget(%q) should allow local targets", rawURL)
		}
	}
}

func TestValidateNavigateTarget_RejectsPrivateLiteralIP(t *testing.T) {
	if _, err := validateNavigateTarget("http://192.168.1.10/app", false, nil); err == nil {
		t.Fatal("validateNavigateTarget should reject private literal IPs")
	}
}

func TestValidateNavigateTarget_RejectsResolvedPrivateIP(t *testing.T) {
	stubNavigateHostResolution(t, func(context.Context, string, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("192.168.1.10")}, nil
	})

	if _, err := validateNavigateTarget("https://example.com/app", false, nil); err == nil {
		t.Fatal("validateNavigateTarget should reject hosts resolving to private IPs")
	}
}

func TestValidateNavigateTarget_AllowsDualStackPublicResolution(t *testing.T) {
	stubNavigateHostResolution(t, func(context.Context, string, string) ([]net.IP, error) {
		return []net.IP{
			net.ParseIP("2606:2800:220:1:248:1893:25c8:1946"),
			net.ParseIP("93.184.216.34"),
		}, nil
	})

	if _, err := validateNavigateTarget("https://dual.example/app", false, nil); err != nil {
		t.Fatalf("validateNavigateTarget should allow public dual-stack resolution: %v", err)
	}
}

func TestValidateNavigateTarget_RejectsMixedPublicPrivateDualStackResolution(t *testing.T) {
	tests := []struct {
		name string
		ips  []net.IP
	}{
		{
			name: "private-v6-first",
			ips:  []net.IP{net.ParseIP("fd00::10"), net.ParseIP("93.184.216.34")},
		},
		{
			name: "public-v4-first",
			ips:  []net.IP{net.ParseIP("93.184.216.34"), net.ParseIP("fd00::10")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stubNavigateHostResolution(t, func(context.Context, string, string) ([]net.IP, error) {
				return tt.ips, nil
			})

			if _, err := validateNavigateTarget("https://mixed.example/app", false, nil); err == nil {
				t.Fatal("validateNavigateTarget should reject mixed public/private DNS answers")
			}
		})
	}
}

func TestValidateNavigateTarget_AllowsResolvedPrivateIPWhenExplicitlyAllowlisted(t *testing.T) {
	stubNavigateHostResolution(t, func(context.Context, string, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("172.18.0.5")}, nil
	})

	target, err := validateNavigateTarget("http://fixtures:80/app", true, nil)
	if err != nil {
		t.Fatalf("validateNavigateTarget should allow explicitly allowlisted private targets: %v", err)
	}
	if target == nil {
		t.Fatal("validateNavigateTarget returned nil target")
	}
	if target.AllowInternal {
		t.Fatal("allowlisted private targets should not disable redirect/internal-IP runtime guards")
	}
	if len(target.TrustedResolvedIP) != 1 || target.TrustedResolvedIP[0] != netip.MustParseAddr("172.18.0.5") {
		t.Fatalf("trustedResolvedIP = %v, want [172.18.0.5]", target.TrustedResolvedIP)
	}
}

func TestValidateNavigateURL_AllowsHTTPHTTPSAndBareHostnames(t *testing.T) {
	for _, rawURL := range []string{
		"https://pinchtab.com",
		"http://pinchtab.test",
		"pinchtab.com",
		"about:blank",
	} {
		if err := validateNavigateURL(rawURL, false); err != nil {
			t.Fatalf("validateNavigateURL(%q) error = %v", rawURL, err)
		}
	}
}

func TestValidateNavigateURL_RejectsOverlongURL(t *testing.T) {
	rawURL := "https://pinchtab.com/" + strings.Repeat("a", navguard.MaxURLLen)
	if err := validateNavigateURL(rawURL, false); err == nil {
		t.Fatal("validateNavigateURL should reject overlong urls")
	}
}

func TestHandleNavigate_RejectsUnsupportedSchemeBeforeCreateTab(t *testing.T) {
	m := &mockBridge{}
	h := New(m, &config.RuntimeConfig{}, nil, nil, nil)

	req := httptest.NewRequest("POST", "/navigate", bytes.NewReader([]byte(`{"url":"file:///etc/passwd"}`)))
	w := httptest.NewRecorder()
	h.HandleNavigate(w, req)

	if w.Code != 400 {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
	if len(m.createTabURLs) != 0 {
		t.Fatalf("CreateTab should not be called for rejected schemes, got %v", m.createTabURLs)
	}
	if !strings.Contains(w.Body.String(), "invalid URL scheme") {
		t.Fatalf("expected invalid URL scheme error, got %s", w.Body.String())
	}
}

func TestHandleNavigate_AllowsFileSchemeWhenEnabled(t *testing.T) {
	m := &mockBridge{}
	h := New(m, &config.RuntimeConfig{AllowFileScheme: true}, nil, nil, nil)

	req := httptest.NewRequest("POST", "/navigate", bytes.NewReader([]byte(`{"url":"file:///tmp/pinchtab.html"}`)))
	w := httptest.NewRecorder()
	h.HandleNavigate(w, req)

	if w.Code != 200 && w.Code != 500 {
		t.Fatalf("expected file scheme navigate to proceed past validation, got %d: %s", w.Code, w.Body.String())
	}
	if len(m.createTabURLs) == 0 {
		t.Fatal("expected CreateTab to be called for opted-in file scheme navigation")
	}
}

func TestHandleTab_AllowsFileSchemeWhenEnabled(t *testing.T) {
	m := &mockBridge{}
	h := New(m, &config.RuntimeConfig{AllowFileScheme: true}, nil, nil, nil)

	body := `{"action":"new","url":"file:///tmp/pinchtab.html"}`
	req := httptest.NewRequest("POST", "/tab", bytes.NewReader([]byte(body)))
	w := httptest.NewRecorder()
	h.HandleTab(w, req)

	if w.Code != 200 && w.Code != 500 {
		t.Fatalf("expected file scheme tab creation to proceed, got %d: %s", w.Code, w.Body.String())
	}
	if len(m.createTabURLs) == 0 {
		t.Fatal("expected CreateTab to be called for opted-in file scheme tab creation")
	}
}

func TestHandleTab_RejectsFileSchemeWhenDisabled(t *testing.T) {
	m := &mockBridge{}
	h := New(m, &config.RuntimeConfig{}, nil, nil, nil)

	body := `{"action":"new","url":"file:///etc/passwd"}`
	req := httptest.NewRequest("POST", "/tab", bytes.NewReader([]byte(body)))
	w := httptest.NewRecorder()
	h.HandleTab(w, req)

	if w.Code != 400 {
		t.Fatalf("expected 400 for file scheme when AllowFileScheme is off, got %d: %s", w.Code, w.Body.String())
	}
	if len(m.createTabURLs) != 0 {
		t.Fatalf("CreateTab should not be called for rejected file scheme, got %v", m.createTabURLs)
	}
}

func TestHandleNavigate_RejectsUnsupportedSchemeForExistingTab(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)

	req := httptest.NewRequest("POST", "/navigate", bytes.NewReader([]byte(`{"tabId":"tab1","url":"javascript:alert(1)"}`)))
	w := httptest.NewRecorder()
	h.HandleNavigate(w, req)

	if w.Code != 400 {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "invalid URL scheme") {
		t.Fatalf("expected invalid URL scheme error, got %s", w.Body.String())
	}
}

func TestHandleNavigateDispatchOnlyReturnsAfterAcceptedBackgroundNavigation(t *testing.T) {
	m := &mockBridge{navigateResult: &bridge.NavigateResult{
		URL: "http://localhost:8765/slow-spa",
	}}
	h := New(m, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/navigate", bytes.NewReader([]byte(
		`{"tabId":"tab1","url":"http://localhost:8765/slow-spa","dispatchOnly":true}`,
	)))
	w := httptest.NewRecorder()
	h.HandleNavigate(w, req)

	if w.Code != 200 {
		t.Fatalf("dispatch-only status = %d: %s", w.Code, w.Body.String())
	}
	if len(m.navigateParams) != 1 || !m.navigateParams[0].DispatchOnly {
		t.Fatalf("navigate params = %+v, want DispatchOnly", m.navigateParams)
	}
	if !strings.Contains(w.Body.String(), `"dispatched":true`) {
		t.Fatalf("dispatch-only receipt missing: %s", w.Body.String())
	}
}

func TestValidateNavigateTarget_AllowsPrivateIPWithTrustedResolveCIDR(t *testing.T) {
	stubNavigateHostResolution(t, func(context.Context, string, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("10.0.0.5")}, nil
	})

	trusted := parseCIDRs([]string{"10.0.0.0/8"})
	target, err := validateNavigateTarget("https://internal.example.com", false, trusted)
	if err != nil {
		t.Fatalf("expected trusted CIDR to allow private IP, got %v", err)
	}
	if target == nil || target.AllowInternal {
		t.Fatal("trusted CIDR override should not set allowInternal (runtime guard should still be active)")
	}
	if len(target.TrustedResolvedIP) != 1 || target.TrustedResolvedIP[0] != netip.MustParseAddr("10.0.0.5") {
		t.Fatalf("expected exact trusted resolved IPs to be captured, got %v", target.TrustedResolvedIP)
	}
}

func TestValidateNavigateTarget_RejectsMixedUntrustedWithTrustedResolveCIDR(t *testing.T) {
	stubNavigateHostResolution(t, func(context.Context, string, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("10.0.0.5"), net.ParseIP("192.168.1.1")}, nil
	})

	trusted := parseCIDRs([]string{"10.0.0.0/8"})
	if _, err := validateNavigateTarget("https://mixed.example.com", false, trusted); err == nil {
		t.Fatal("expected mixed trusted/untrusted private IPs to be blocked")
	}
}

func TestHandleNavigate_AllowsPrivateIPWithTrustedResolveCIDR(t *testing.T) {
	stubNavigateHostResolution(t, func(context.Context, string, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("198.18.0.10")}, nil
	})

	m := &mockBridge{}
	h := New(m, &config.RuntimeConfig{
		TrustedResolveCIDRs: []string{"198.18.0.0/15"},
	}, nil, nil, nil)

	req := httptest.NewRequest("POST", "/navigate", bytes.NewReader([]byte(`{"url":"https://benchmark.example.com"}`)))
	w := httptest.NewRecorder()
	h.HandleNavigate(w, req)

	if w.Code == 403 {
		t.Fatalf("expected trusted resolve CIDR to allow navigation, got 403: %s", w.Body.String())
	}
	if len(m.createTabURLs) == 0 {
		t.Fatal("expected CreateTab to be called for trusted resolve CIDR navigation")
	}
}

func TestValidateNavigateRemoteIPAddress_AllowsExactTrustedResolvedIP(t *testing.T) {
	if err := navguard.ValidateRemoteIP("10.1.2.3", nil, []netip.Addr{netip.MustParseAddr("10.1.2.3")}); err != nil {
		t.Fatalf("expected exact trusted resolved IP to be allowed, got %v", err)
	}
}

func TestValidateNavigateRemoteIPAddress_RejectsDifferentIPInSameCIDR(t *testing.T) {
	err := navguard.ValidateRemoteIP("10.1.2.4", nil, []netip.Addr{netip.MustParseAddr("10.1.2.3")})
	if err == nil {
		t.Fatal("expected different runtime IP in same CIDR to be blocked")
	}
	if !strings.Contains(err.Error(), "blocked remote IP") {
		t.Fatalf("expected blocked remote IP error, got %v", err)
	}
}

func TestParseCIDRs_TreatsBareIPsAsSingleHosts(t *testing.T) {
	cidrs := parseCIDRs([]string{"10.1.2.3", "fd00::1234"})
	if len(cidrs) != 2 {
		t.Fatalf("parseCIDRs() returned %d entries, want 2", len(cidrs))
	}
	if got := cidrs[0].String(); got != "10.1.2.3/32" {
		t.Fatalf("IPv4 bare IP parsed as %q, want 10.1.2.3/32", got)
	}
	if got := cidrs[1].String(); got != "fd00::1234/128" {
		t.Fatalf("IPv6 bare IP parsed as %q, want fd00::1234/128", got)
	}
}

func TestHandleNavigate_AllowsLocalhostWithoutResolver(t *testing.T) {
	m := &mockBridge{}
	h := New(m, &config.RuntimeConfig{}, nil, nil, nil)

	req := httptest.NewRequest("POST", "/navigate", bytes.NewReader([]byte(`{"url":"http://localhost:3000"}`)))
	w := httptest.NewRecorder()
	h.HandleNavigate(w, req)

	if w.Code != 200 && w.Code != 500 {
		t.Fatalf("expected localhost navigate to proceed, got %d: %s", w.Code, w.Body.String())
	}
	if len(m.createTabURLs) == 0 {
		t.Fatal("expected CreateTab to be called for localhost navigate")
	}
}

func TestHandleNavigate_RejectsResolvedPrivateIPBeforeCreateTab(t *testing.T) {
	stubNavigateHostResolution(t, func(context.Context, string, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("10.0.0.5")}, nil
	})

	m := &mockBridge{}
	h := New(m, &config.RuntimeConfig{}, nil, nil, nil)

	req := httptest.NewRequest("POST", "/navigate", bytes.NewReader([]byte(`{"url":"https://example.com"}`)))
	w := httptest.NewRecorder()
	h.HandleNavigate(w, req)

	if w.Code != 403 {
		t.Fatalf("expected 403, got %d: %s", w.Code, w.Body.String())
	}
	if len(m.createTabURLs) != 0 {
		t.Fatalf("CreateTab should not be called for blocked targets, got %v", m.createTabURLs)
	}
	if !strings.Contains(w.Body.String(), "blocked private/internal IP") || !strings.Contains(w.Body.String(), `"code":"target_internal_blocked"`) {
		t.Fatalf("expected blocked private/internal IP error with its code, got %s", w.Body.String())
	}
}

func TestHandleNavigate_UnresolvableHostIs502NamingTheHost(t *testing.T) {
	stubNavigateHostResolution(t, func(context.Context, string, string) ([]net.IP, error) {
		return nil, errors.New("no such host")
	})

	m := &mockBridge{}
	h := New(m, &config.RuntimeConfig{}, nil, nil, nil)

	req := httptest.NewRequest("POST", "/navigate", bytes.NewReader([]byte(`{"url":"http://no-such-host.invalid/"}`)))
	w := httptest.NewRecorder()
	h.HandleNavigate(w, req)

	body := w.Body.String()
	if w.Code != http.StatusBadGateway || !strings.Contains(body, `"code":"host_unresolved"`) || !strings.Contains(body, "no-such-host.invalid") {
		t.Fatalf("expected 502 host_unresolved naming the host, got %d: %s", w.Code, body)
	}
	if len(m.createTabURLs) != 0 {
		t.Fatalf("CreateTab should not be called for an unresolved host, got %v", m.createTabURLs)
	}
}

func TestHandleNavigate_AllowsResolvedPrivateIPWhenIDPIAllowlisted(t *testing.T) {
	stubNavigateHostResolution(t, func(context.Context, string, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("172.18.0.5")}, nil
	})

	m := &mockBridge{}
	h := New(m, &config.RuntimeConfig{
		AllowedDomains: []string{"fixtures"},
		IDPI: config.IDPIConfig{
			Enabled:    true,
			StrictMode: true,
		},
	}, nil, nil, nil)

	req := httptest.NewRequest("POST", "/navigate", bytes.NewReader([]byte(`{"url":"http://fixtures:80/buttons.html"}`)))
	w := httptest.NewRecorder()
	h.HandleNavigate(w, req)

	if w.Code != 200 && w.Code != 500 {
		t.Fatalf("expected allowlisted internal navigate to proceed, got %d: %s", w.Code, w.Body.String())
	}
	if len(m.createTabURLs) == 0 {
		t.Fatal("expected CreateTab to be called for allowlisted internal navigate")
	}
}

func TestHandleNavigate_RejectsOverlongURL(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	longURL := "https://pinchtab.com/" + strings.Repeat("a", navguard.MaxURLLen)

	req := httptest.NewRequest("POST", "/navigate", bytes.NewReader([]byte(`{"url":"`+longURL+`"}`)))
	w := httptest.NewRecorder()
	h.HandleNavigate(w, req)

	if w.Code != 400 {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "url too long") {
		t.Fatalf("expected url too long error, got %s", w.Body.String())
	}
}

func TestHandleTabNavigate_MissingTabID(t *testing.T) {
	stubNavigateHostResolution(t, func(context.Context, string, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	})
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/tabs//navigate", bytes.NewReader([]byte(`{"url":"https://pinchtab.com"}`)))
	w := httptest.NewRecorder()
	h.HandleTabNavigate(w, req)
	if w.Code != 400 {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestHandleTabNavigate_TabIDMismatch(t *testing.T) {
	stubNavigateHostResolution(t, func(context.Context, string, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	})
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/tabs/tab_abc/navigate", bytes.NewReader([]byte(`{"tabId":"tab_other","url":"https://pinchtab.com"}`)))
	req.SetPathValue("id", "tab_abc")
	w := httptest.NewRecorder()
	h.HandleTabNavigate(w, req)
	if w.Code != 400 {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestHandleTab_InvalidJSON(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/tab", bytes.NewReader([]byte(`not json`)))
	w := httptest.NewRecorder()
	h.HandleTab(w, req)
	if w.Code != 400 {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestHandleTab_InvalidAction(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	body := `{"action":"invalid"}`
	req := httptest.NewRequest("POST", "/tab", bytes.NewReader([]byte(body)))
	w := httptest.NewRecorder()
	h.HandleTab(w, req)
	if w.Code != 400 {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestHandleTab_CloseActionUnsupported(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	body := `{"action":"close"}`
	req := httptest.NewRequest("POST", "/tab", bytes.NewReader([]byte(body)))
	w := httptest.NewRecorder()
	h.HandleTab(w, req)
	if w.Code != 400 {
		t.Errorf("expected 400, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "/close") {
		t.Fatalf("expected /close hint, got %s", w.Body.String())
	}
}

func TestHandleTab_RejectsUnsupportedScheme(t *testing.T) {
	for _, scheme := range []string{"file:///etc/passwd", "javascript:alert(1)", "chrome://settings"} {
		m := &mockBridge{}
		h := New(m, &config.RuntimeConfig{}, nil, nil, nil)
		body := `{"action":"new","url":"` + scheme + `"}`
		req := httptest.NewRequest("POST", "/tab", bytes.NewReader([]byte(body)))
		w := httptest.NewRecorder()
		h.HandleTab(w, req)
		if w.Code != 400 {
			t.Errorf("scheme %q: expected 400, got %d: %s", scheme, w.Code, w.Body.String())
		}
		if len(m.createTabURLs) != 0 {
			t.Errorf("scheme %q: CreateTab should not be called but was", scheme)
		}
	}
}

func TestHandleTab_RejectsPrivateLiteralIP(t *testing.T) {
	m := &mockBridge{}
	h := New(m, &config.RuntimeConfig{}, nil, nil, nil)
	body := `{"action":"new","url":"http://192.168.1.1/"}`
	req := httptest.NewRequest("POST", "/tab", bytes.NewReader([]byte(body)))
	w := httptest.NewRecorder()
	h.HandleTab(w, req)
	if w.Code != 403 {
		t.Fatalf("expected 403, got %d: %s", w.Code, w.Body.String())
	}
	if len(m.createTabURLs) != 0 {
		t.Fatalf("CreateTab should not be called for blocked targets")
	}
}

func TestHandleTab_RejectsResolvedPrivateIP(t *testing.T) {
	stubNavigateHostResolution(t, func(context.Context, string, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("10.0.0.5")}, nil
	})
	m := &mockBridge{}
	h := New(m, &config.RuntimeConfig{}, nil, nil, nil)
	body := `{"action":"new","url":"https://example.com"}`
	req := httptest.NewRequest("POST", "/tab", bytes.NewReader([]byte(body)))
	w := httptest.NewRecorder()
	h.HandleTab(w, req)
	if w.Code != 403 {
		t.Fatalf("expected 403, got %d: %s", w.Code, w.Body.String())
	}
	if len(m.createTabURLs) != 0 {
		t.Fatalf("CreateTab should not be called for blocked targets")
	}
}

func TestHandleTab_AllowsValidURL(t *testing.T) {
	stubNavigateHostResolution(t, func(context.Context, string, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	})
	m := &mockBridge{}
	h := New(m, &config.RuntimeConfig{}, nil, nil, nil)
	body := `{"action":"new","url":"https://example.com"}`
	req := httptest.NewRequest("POST", "/tab", bytes.NewReader([]byte(body)))
	w := httptest.NewRecorder()
	h.HandleTab(w, req)
	if w.Code != 200 && w.Code != 500 {
		t.Fatalf("expected valid URL to proceed, got %d: %s", w.Code, w.Body.String())
	}
	if len(m.createTabURLs) == 0 {
		t.Fatal("expected CreateTab to be called for valid URL")
	}
}

func TestIsNavigateAbortedOnBinary(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		url    string
		expect bool
	}{
		{"gz file with ERR_ABORTED", fmt.Errorf("net::ERR_ABORTED"), "https://example.com/file.gz", true},
		{"xml.gz file with ERR_ABORTED", fmt.Errorf("net::ERR_ABORTED"), "https://example.com/sitemap.xml.gz", true},
		{"zip file with ERR_ABORTED", fmt.Errorf("net::ERR_ABORTED"), "https://example.com/archive.zip", true},
		{"pdf file with ERR_ABORTED", fmt.Errorf("net::ERR_ABORTED"), "https://example.com/doc.pdf", true},
		{"gz with query param", fmt.Errorf("net::ERR_ABORTED"), "https://example.com/file.gz?token=abc", true},
		{"html file with ERR_ABORTED", fmt.Errorf("net::ERR_ABORTED"), "https://example.com/page.html", false},
		{"gz file without ERR_ABORTED", fmt.Errorf("net::ERR_CONNECTION_REFUSED"), "https://example.com/file.gz", false},
		{"html file different error", fmt.Errorf("timeout"), "https://example.com/page.html", false},
		{"nil error", nil, "https://example.com/file.gz", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := isNavigateAbortedOnBinary(tt.err, tt.url)
			if result != tt.expect {
				t.Errorf("isNavigateAbortedOnBinary(%v, %q) = %v, want %v", tt.err, tt.url, result, tt.expect)
			}
		})
	}
}

func TestHandleNavigate_PageLoadFailureNamesTheNetError(t *testing.T) {
	stubNavigateHostResolution(t, func(context.Context, string, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	})
	for _, tc := range []struct {
		name         string
		navErr       error
		wantStatus   int
		wantCode     string
		wantNetError string
	}{
		{"connection refused", fmt.Errorf("%w net::ERR_CONNECTION_REFUSED", bridge.ErrPageLoadFailed), http.StatusBadGateway, "page_load_failed", "ERR_CONNECTION_REFUSED"},
		{"no net error", fmt.Errorf("%w: https://example.com could not be loaded", bridge.ErrPageLoadFailed), http.StatusBadGateway, "page_load_failed", ""},
		{"invalid url", fmt.Errorf("%w net::ERR_INVALID_URL", bridge.ErrPageLoadFailed), http.StatusBadRequest, "error", ""},
		{"redirect limit", bridge.ErrTooManyRedirects, http.StatusUnprocessableEntity, "error", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := New(&mockBridge{navigateErr: tc.navErr}, &config.RuntimeConfig{}, nil, nil, nil)
			w := httptest.NewRecorder()
			h.HandleNavigate(w, httptest.NewRequest("POST", "/navigate", bytes.NewReader([]byte(`{"url":"https://example.com"}`))))

			var resp struct {
				Code    string `json:"code"`
				Details struct {
					NetError string `json:"netError"`
				} `json:"details"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if w.Code != tc.wantStatus || resp.Code != tc.wantCode || resp.Details.NetError != tc.wantNetError {
				t.Fatalf("got %d %q netError %q, want %d %q netError %q: %s",
					w.Code, resp.Code, resp.Details.NetError, tc.wantStatus, tc.wantCode, tc.wantNetError, w.Body.String())
			}
		})
	}
}
