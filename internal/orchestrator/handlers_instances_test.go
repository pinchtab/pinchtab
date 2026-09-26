package orchestrator

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/config"
	"github.com/pinchtab/pinchtab/internal/profiles"
)

func TestHandleLaunchByNameRejectsNameField(t *testing.T) {
	o := NewOrchestratorWithRunner(t.TempDir(), &mockRunner{portAvail: true})

	req := httptest.NewRequest(http.MethodPost, "/instances/launch", strings.NewReader(`{"name":"work","mode":"headed"}`))
	w := httptest.NewRecorder()

	o.handleLaunchByName(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusBadRequest)
	}
	if !strings.Contains(w.Body.String(), "name is not supported on /instances/launch") {
		t.Fatalf("body = %q, want unsupported-name message", w.Body.String())
	}
}

func TestInstanceStartEndpointsRejectUnknownProfileKeysWithoutLaunching(t *testing.T) {
	for _, path := range []string{"/instances/start", "/instances/launch"} {
		for _, key := range []string{"profile", "profileName"} {
			for _, chunked := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/chunked=%t", path, key, chunked), func(t *testing.T) {
					runner := &mockRunner{portAvail: true}
					o := NewOrchestratorWithRunner(t.TempDir(), runner)
					req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(fmt.Sprintf(`{"%s":"work"}`, key)))
					if chunked {
						req.ContentLength = -1
						req.TransferEncoding = []string{"chunked"}
					}
					w := httptest.NewRecorder()

					if path == "/instances/start" {
						o.handleStartInstance(w, req)
					} else {
						o.handleLaunchByName(w, req)
					}

					if w.Code != http.StatusBadRequest {
						t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
					}
					for _, want := range []string{`unknown field \"` + key + `\"`, "profileId"} {
						if !strings.Contains(w.Body.String(), want) {
							t.Fatalf("body %q does not contain %q", w.Body.String(), want)
						}
					}
					if runner.runCalled || len(o.List()) != 0 {
						t.Fatal("an invalid profile key started an instance")
					}
				})
			}
		}
	}
}

func TestHandleStartInstanceMissingProfileNamesTheCreateRemedy(t *testing.T) {
	runner := &mockRunner{portAvail: true}
	o := NewOrchestratorWithRunner(t.TempDir(), runner)
	o.profiles = profiles.NewProfileManager(t.TempDir())
	req := httptest.NewRequest(http.MethodPost, "/instances/start", strings.NewReader(`{"profileId":"missing"}`))
	w := httptest.NewRecorder()

	o.handleStartInstance(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", w.Code, w.Body.String())
	}
	for _, want := range []string{"profile_not_found", "pinchtab profiles create"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Fatalf("body %q does not contain %q", w.Body.String(), want)
		}
	}
	if runner.runCalled || len(o.List()) != 0 {
		t.Fatal("a missing profile started an instance")
	}
}

func TestHandleLaunchByNameAliasesStartSemantics(t *testing.T) {
	old := processAliveFunc
	processAliveFunc = func(pid int) bool { return pid > 0 }
	defer func() { processAliveFunc = old }()
	stubPortAvailability(t, func(int) bool { return true })

	baseDir := t.TempDir()
	runner := &mockRunner{portAvail: true}
	o := NewOrchestratorWithRunner(baseDir, runner)
	pm := profiles.NewProfileManager(baseDir)
	if err := pm.CreateWithMeta("work", profiles.ProfileMeta{}); err != nil {
		t.Fatalf("CreateWithMeta: %v", err)
	}
	o.profiles = pm

	req := httptest.NewRequest(http.MethodPost, "/instances/launch", strings.NewReader(`{"profileId":"work","mode":"headed"}`))
	w := httptest.NewRecorder()

	o.handleLaunchByName(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d body=%s", w.Code, http.StatusCreated, w.Body.String())
	}
	if !runner.runCalled {
		t.Fatal("expected instance launch to invoke the runner")
	}

	var inst bridge.Instance
	if err := json.NewDecoder(w.Body).Decode(&inst); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if inst.ProfileName != "work" {
		t.Fatalf("ProfileName = %q, want %q", inst.ProfileName, "work")
	}
	if inst.Mode != "headed" {
		t.Fatalf("Mode = %q, want %q", inst.Mode, "headed")
	}
	if inst.Headless {
		t.Fatal("Headless = true, want false for mode=headed")
	}
}

func TestHandleStartInstanceRejectsExtensionPaths(t *testing.T) {
	o := NewOrchestratorWithRunner(t.TempDir(), &mockRunner{portAvail: true})

	req := httptest.NewRequest(http.MethodPost, "/instances/start", strings.NewReader(`{"extensionPaths":["/tmp/malicious-ext"]}`))
	w := httptest.NewRecorder()

	o.handleStartInstance(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d body=%s", w.Code, http.StatusBadRequest, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "extensionPaths are not supported on instance start requests") {
		t.Fatalf("body = %q, want extensionPaths rejection message", w.Body.String())
	}
}

func TestHandleLaunchByNameRejectsExtensionPaths(t *testing.T) {
	o := NewOrchestratorWithRunner(t.TempDir(), &mockRunner{portAvail: true})

	req := httptest.NewRequest(http.MethodPost, "/instances/launch", strings.NewReader(`{"extensionPaths":["/tmp/malicious-ext"]}`))
	w := httptest.NewRecorder()

	o.handleLaunchByName(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d body=%s", w.Code, http.StatusBadRequest, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "extensionPaths are not supported on instance start requests") {
		t.Fatalf("body = %q, want extensionPaths rejection message", w.Body.String())
	}
}

func TestHandleStartInstance_AppliesSecurityPolicyOverride(t *testing.T) {
	old := processAliveFunc
	processAliveFunc = func(pid int) bool { return pid > 0 }
	defer func() { processAliveFunc = old }()
	stubPortAvailability(t, func(int) bool { return true })

	runner := &mockRunner{portAvail: true}
	o := NewOrchestratorWithRunner(t.TempDir(), runner)
	o.ApplyRuntimeConfig(&config.RuntimeConfig{
		AllowedDomains: []string{"127.0.0.1", "localhost"},
	})

	req := httptest.NewRequest(http.MethodPost, "/instances/start", strings.NewReader(`{"mode":"headed","securityPolicy":{"allowedDomains":["wikipedia.org","localhost"]}}`))
	w := httptest.NewRecorder()

	o.handleStartInstance(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d body=%s", w.Code, http.StatusCreated, w.Body.String())
	}
	if !runner.runCalled {
		t.Fatal("expected instance launch to invoke the runner")
	}

	var inst bridge.Instance
	if err := json.NewDecoder(w.Body).Decode(&inst); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if inst.Mode != "headed" {
		t.Fatalf("Mode = %q, want %q", inst.Mode, "headed")
	}
	if inst.SecurityPolicy == nil {
		t.Fatal("expected securityPolicy on instance response")
	}
	want := []string{"127.0.0.1", "localhost", "wikipedia.org"}
	if len(inst.SecurityPolicy.AllowedDomains) != len(want) {
		t.Fatalf("securityPolicy.allowedDomains = %v, want %v", inst.SecurityPolicy.AllowedDomains, want)
	}
	for i := range want {
		if inst.SecurityPolicy.AllowedDomains[i] != want[i] {
			t.Fatalf("securityPolicy.allowedDomains = %v, want %v", inst.SecurityPolicy.AllowedDomains, want)
		}
	}

	cfgPath := envMap(runner.env)["PINCHTAB_CONFIG"]
	if cfgPath == "" {
		t.Fatal("PINCHTAB_CONFIG missing from child env")
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read child config: %v", err)
	}
	var childCfg config.FileConfig
	if err := json.Unmarshal(data, &childCfg); err != nil {
		t.Fatalf("decode child config: %v", err)
	}
	if len(childCfg.Security.AllowedDomains) != len(want) {
		t.Fatalf("child security.allowedDomains = %v, want %v", childCfg.Security.AllowedDomains, want)
	}
	for i := range want {
		if childCfg.Security.AllowedDomains[i] != want[i] {
			t.Fatalf("child security.allowedDomains = %v, want %v", childCfg.Security.AllowedDomains, want)
		}
	}
}

func TestHandleStartInstance_RejectsInvalidSecurityPolicyOverride(t *testing.T) {
	o := NewOrchestratorWithRunner(t.TempDir(), &mockRunner{portAvail: true})

	req := httptest.NewRequest(http.MethodPost, "/instances/start", strings.NewReader(`{"securityPolicy":{"allowedDomains":["bad domain"]}}`))
	w := httptest.NewRecorder()

	o.handleStartInstance(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d body=%s", w.Code, http.StatusBadRequest, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "invalid securityPolicy.allowedDomains") {
		t.Fatalf("body = %q, want securityPolicy validation message", w.Body.String())
	}
}

func setupTargetsOrchestrator(t *testing.T) *Orchestrator {
	t.Helper()
	old := processAliveFunc
	processAliveFunc = func(pid int) bool { return pid > 0 }
	t.Cleanup(func() { processAliveFunc = old })
	stubPortAvailability(t, func(int) bool { return true })

	o := NewOrchestratorWithRunner(t.TempDir(), &mockRunner{portAvail: true})
	o.ApplyRuntimeConfig(&config.RuntimeConfig{
		DefaultTarget: "chrome-local",
		Targets: config.BrowserTargetsConfig{
			"chrome-local": {Provider: config.BrowserChrome},
			"cloak-1":      {Provider: config.BrowserCloak},
		},
	})
	return o
}

func TestHandleStartInstance_LegacyConfigEmptyBody_NoTargetFields(t *testing.T) {
	old := processAliveFunc
	processAliveFunc = func(pid int) bool { return pid > 0 }
	defer func() { processAliveFunc = old }()
	stubPortAvailability(t, func(int) bool { return true })

	o := NewOrchestratorWithRunner(t.TempDir(), &mockRunner{portAvail: true})

	req := httptest.NewRequest(http.MethodPost, "/instances/start", strings.NewReader(``))
	req.ContentLength = 0
	w := httptest.NewRecorder()

	o.handleStartInstance(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d body=%s", w.Code, http.StatusCreated, w.Body.String())
	}
	body := w.Body.String()
	if strings.Contains(body, `"browserTarget"`) || strings.Contains(body, `"browserProvider"`) {
		t.Fatalf("legacy config must not emit target/provider keys; body=%s", body)
	}
}

func TestHandleStartInstance_TargetsConfigValid_EchoesValues(t *testing.T) {
	o := setupTargetsOrchestrator(t)

	req := httptest.NewRequest(http.MethodPost, "/instances/start", strings.NewReader(`{"browser":"cloak"}`))
	w := httptest.NewRecorder()

	o.handleStartInstance(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d body=%s", w.Code, http.StatusCreated, w.Body.String())
	}
	// browserTarget/browserProvider are hidden from JSON (json:"-"),
	// so verify via the orchestrator's internal state instead.
	body := w.Body.String()
	if strings.Contains(body, `"browserTarget"`) || strings.Contains(body, `"browserProvider"`) {
		t.Fatalf("JSON response must not contain browserTarget/browserProvider; body=%s", body)
	}
	instances := o.List()
	if len(instances) != 1 {
		t.Fatalf("expected 1 instance, got %d", len(instances))
	}
	if instances[0].Browser != config.BrowserCloak {
		t.Fatalf("internal Browser = %q, want cloak", instances[0].Browser)
	}
}

func TestHandleStartInstance_TargetsConfigBadBrowser_Rejects400(t *testing.T) {
	o := setupTargetsOrchestrator(t)

	// "ghost-chrome" is a recognized provider but has no configured target.
	req := httptest.NewRequest(http.MethodPost, "/instances/start", strings.NewReader(`{"browser":"ghost-chrome"}`))
	w := httptest.NewRecorder()

	o.handleStartInstance(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 body=%s", w.Code, w.Body.String())
	}
}

func TestHandleLaunchByName_LegacyConfigEmptyBody_NoTargetFields(t *testing.T) {
	old := processAliveFunc
	processAliveFunc = func(pid int) bool { return pid > 0 }
	defer func() { processAliveFunc = old }()
	stubPortAvailability(t, func(int) bool { return true })

	o := NewOrchestratorWithRunner(t.TempDir(), &mockRunner{portAvail: true})

	req := httptest.NewRequest(http.MethodPost, "/instances/launch", strings.NewReader(``))
	req.ContentLength = 0
	w := httptest.NewRecorder()

	o.handleLaunchByName(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d body=%s", w.Code, http.StatusCreated, w.Body.String())
	}
	body := w.Body.String()
	if strings.Contains(body, `"browserTarget"`) || strings.Contains(body, `"browserProvider"`) {
		t.Fatalf("legacy config must not emit target/provider keys; body=%s", body)
	}
}

func TestHandleLaunchByName_TargetsConfigValid_EchoesValues(t *testing.T) {
	o := setupTargetsOrchestrator(t)

	req := httptest.NewRequest(http.MethodPost, "/instances/launch", strings.NewReader(`{"browser":"chrome"}`))
	w := httptest.NewRecorder()

	o.handleLaunchByName(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d body=%s", w.Code, http.StatusCreated, w.Body.String())
	}
	// browserTarget/browserProvider are hidden from JSON (json:"-"),
	// so verify via the orchestrator's internal state instead.
	body := w.Body.String()
	if strings.Contains(body, `"browserTarget"`) || strings.Contains(body, `"browserProvider"`) {
		t.Fatalf("JSON response must not contain browserTarget/browserProvider; body=%s", body)
	}
	instances := o.List()
	if len(instances) != 1 {
		t.Fatalf("expected 1 instance, got %d", len(instances))
	}
	if instances[0].Browser != config.BrowserChrome {
		t.Fatalf("internal Browser = %q, want chrome", instances[0].Browser)
	}
}

func TestHandleLaunchByName_TargetsConfigBadBrowser_Rejects400(t *testing.T) {
	o := setupTargetsOrchestrator(t)

	// "ghost-chrome" is a recognized provider but has no configured target.
	req := httptest.NewRequest(http.MethodPost, "/instances/launch", strings.NewReader(`{"browser":"ghost-chrome"}`))
	w := httptest.NewRecorder()

	o.handleLaunchByName(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 body=%s", w.Code, w.Body.String())
	}
}

func TestHandleAttachInstanceRejectsUnknownProvider(t *testing.T) {
	o := NewOrchestratorWithRunner(t.TempDir(), &mockRunner{portAvail: true})
	o.ApplyRuntimeConfig(&config.RuntimeConfig{
		AttachEnabled:      true,
		AttachAllowHosts:   []string{"127.0.0.1"},
		AttachAllowSchemes: []string{"ws"},
	})

	req := httptest.NewRequest(http.MethodPost, "/instances/attach", strings.NewReader(`{
		"cdpUrl":"ws://127.0.0.1:9222/devtools/browser/abc",
		"provider":"cloack"
	}`))
	w := httptest.NewRecorder()

	o.handleAttachInstance(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "unknown browser") {
		t.Fatalf("body = %q, want unknown browser message", w.Body.String())
	}
}

func TestHandleAttachInstanceUsesDefaultBrowserTargetWhenOmitted(t *testing.T) {
	stubAttachBridgeHealthy(t)
	runner := &mockRunner{portAvail: true}
	o := setupAttachTargetsOrchestrator(t, runner)
	republishCfg(o, func(c *config.RuntimeConfig) { c.DefaultTarget = "cloak-1" })

	req := httptest.NewRequest(http.MethodPost, "/instances/attach", strings.NewReader(`{
		"name":"attached-cloak",
		"cdpUrl":"ws://127.0.0.1:9222/devtools/browser/abc"
	}`))
	w := httptest.NewRecorder()

	o.handleAttachInstance(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 body=%s", w.Code, w.Body.String())
	}
	// browserTarget/browserProvider are hidden from JSON (json:"-"),
	// so verify via the orchestrator's internal state instead.
	var inst bridge.Instance
	if err := json.NewDecoder(w.Body).Decode(&inst); err != nil {
		t.Fatalf("decode: %v", err)
	}
	instances := o.List()
	if len(instances) != 1 {
		t.Fatalf("expected 1 instance, got %d", len(instances))
	}
	if instances[0].Browser != config.BrowserCloak {
		t.Fatalf("internal Browser = %q, want cloak", instances[0].Browser)
	}

	target, status, err := o.FirstRunningURLForRequest(httptest.NewRequest(http.MethodGet, "/text", nil))
	if err != nil {
		t.Fatalf("FirstRunningURLForRequest error status=%d err=%v", status, err)
	}
	if target != inst.URL {
		t.Fatalf("target URL = %q, want attached URL %q", target, inst.URL)
	}
}

func TestHandleAttachInstanceExplicitBrowserTargetRoutes(t *testing.T) {
	stubAttachBridgeHealthy(t)
	runner := &mockRunner{portAvail: true}
	o := setupAttachTargetsOrchestrator(t, runner)

	req := httptest.NewRequest(http.MethodPost, "/instances/attach", strings.NewReader(`{
		"name":"attached-cloak",
		"cdpUrl":"ws://127.0.0.1:9222/devtools/browser/abc",
		"browser":"cloak"
	}`))
	w := httptest.NewRecorder()

	o.handleAttachInstance(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 body=%s", w.Code, w.Body.String())
	}
	// browserTarget/browserProvider are hidden from JSON (json:"-"),
	// so verify via the orchestrator's internal state instead.
	instances := o.List()
	if len(instances) != 1 {
		t.Fatalf("expected 1 instance, got %d", len(instances))
	}
	if instances[0].Browser != config.BrowserCloak {
		t.Fatalf("internal Browser = %q, want cloak", instances[0].Browser)
	}
	wantArgs := []string{"bridge", "--cdp-attach", "ws://127.0.0.1:9222/devtools/browser/abc", "--browser", "cloak", "--remote-browser-name", "attached-cloak"}
	if !slices.Equal(runner.args, wantArgs) {
		t.Fatalf("runner args = %v, want supported bridge command surface %v", runner.args, wantArgs)
	}

	var inst bridge.Instance
	if err := json.NewDecoder(w.Body).Decode(&inst); err != nil {
		t.Fatalf("decode: %v", err)
	}
	target, status, err := o.FirstRunningURLForRequest(httptest.NewRequest(http.MethodGet, "/text?browser=cloak", nil))
	if err != nil {
		t.Fatalf("FirstRunningURLForRequest error status=%d err=%v", status, err)
	}
	if target != inst.URL {
		t.Fatalf("target URL = %q, want attached URL %q", target, inst.URL)
	}
}

func TestHandleAttachInstanceRejectsUnknownBrowser(t *testing.T) {
	runner := &mockRunner{portAvail: true}
	o := setupAttachTargetsOrchestrator(t, runner)

	// "ghost-chrome" is a recognized provider but has no configured target.
	req := httptest.NewRequest(http.MethodPost, "/instances/attach", strings.NewReader(`{
		"name":"attached-ghost",
		"cdpUrl":"ws://127.0.0.1:9222/devtools/browser/abc",
		"browser":"ghost-chrome"
	}`))
	w := httptest.NewRecorder()

	o.handleAttachInstance(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 body=%s", w.Code, w.Body.String())
	}
	if runner.runCalled {
		t.Fatal("unknown browser should be rejected before starting child bridge")
	}
}

func TestHandleAttachInstanceRejectsProviderTargetConflict(t *testing.T) {
	runner := &mockRunner{portAvail: true}
	o := setupAttachTargetsOrchestrator(t, runner)

	req := httptest.NewRequest(http.MethodPost, "/instances/attach", strings.NewReader(`{
		"name":"attached-conflict",
		"cdpUrl":"ws://127.0.0.1:9222/devtools/browser/abc",
		"browser":"cloak",
		"provider":"chrome"
	}`))
	w := httptest.NewRecorder()

	o.handleAttachInstance(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "conflicts with browserTarget") {
		t.Fatalf("body = %q, want provider conflict message", w.Body.String())
	}
	if runner.runCalled {
		t.Fatal("provider conflict should be rejected before starting child bridge")
	}
}

func TestHandleAttachBridgeUsesDefaultBrowserTarget(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			t.Fatalf("path = %q, want /health", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	o := setupAttachTargetsOrchestrator(t, &mockRunner{portAvail: true})
	o.client = backend.Client()
	republishCfg(o, func(c *config.RuntimeConfig) {
		c.DefaultTarget = "cloak-1"
		c.AttachAllowHosts = []string{"*"}
		c.AttachAllowSchemes = []string{"http"}
	})

	req := httptest.NewRequest(http.MethodPost, "/instances/attach-bridge", strings.NewReader(fmt.Sprintf(`{
		"name":"attached-bridge",
		"baseUrl":%q
	}`, backend.URL)))
	w := httptest.NewRecorder()

	o.handleAttachBridge(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 body=%s", w.Code, w.Body.String())
	}
	// browserTarget/browserProvider are hidden from JSON (json:"-"),
	// so verify via the orchestrator's internal state instead.
	instances := o.List()
	if len(instances) != 1 {
		t.Fatalf("expected 1 instance, got %d", len(instances))
	}
	if instances[0].Browser != config.BrowserCloak {
		t.Fatalf("internal Browser = %q, want cloak", instances[0].Browser)
	}

	target, status, err := o.FirstRunningURLForRequest(httptest.NewRequest(http.MethodGet, "/tabs", nil))
	if err != nil {
		t.Fatalf("FirstRunningURLForRequest error status=%d err=%v", status, err)
	}
	if target != backend.URL {
		t.Fatalf("target URL = %q, want bridge URL %q", target, backend.URL)
	}
}

func setupAttachTargetsOrchestrator(t *testing.T, runner *mockRunner) *Orchestrator {
	t.Helper()
	old := processAliveFunc
	processAliveFunc = func(pid int) bool { return pid > 0 }
	t.Cleanup(func() { processAliveFunc = old })
	if runner.newCmd == nil {
		runner.newCmd = newBlockingMockCmdFactory(t)
	}

	o := NewOrchestratorWithRunner(t.TempDir(), runner)
	o.ApplyRuntimeConfig(&config.RuntimeConfig{
		AttachEnabled:      true,
		AttachAllowHosts:   []string{"127.0.0.1"},
		AttachAllowSchemes: []string{"ws"},
		DefaultTarget:      "chrome-local",
		Targets: config.BrowserTargetsConfig{
			"chrome-local": {Provider: config.BrowserChrome},
			"cloak-1":      {Provider: config.BrowserCloak},
		},
	})
	return o
}

func setupFallbackOrchestrator(t *testing.T) *Orchestrator {
	t.Helper()
	old := processAliveFunc
	processAliveFunc = func(pid int) bool { return pid > 0 }
	t.Cleanup(func() { processAliveFunc = old })
	stubPortAvailability(t, func(int) bool { return true })

	o := NewOrchestratorWithRunner(t.TempDir(), &mockRunner{portAvail: true})
	o.ApplyRuntimeConfig(&config.RuntimeConfig{
		DefaultTarget: "chrome-local",
		Targets: config.BrowserTargetsConfig{
			"chrome-local": {Provider: config.BrowserChrome},
			"cloak-1":      {Provider: config.BrowserCloak},
			"backup":       {Provider: config.BrowserChrome},
		},
		FallbackOrder: []string{"cloak-1"},
	})
	return o
}

func TestHandleStartInstance_RequestFallbackTargets_Wins(t *testing.T) {
	fastPolling(t)
	o := setupFallbackOrchestrator(t)
	fl := fakeLauncherForOrch(t, o, []scriptedOutcome{
		{target: "chrome-local", failReason: ReasonBinaryMissing},
		{target: "backup", succeed: true},
	})

	body := `{"browser":"chrome","fallbackTargets":["backup"]}`
	req := httptest.NewRequest(http.MethodPost, "/instances/start", strings.NewReader(body))
	w := httptest.NewRecorder()

	o.handleStartInstance(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d body=%s", w.Code, http.StatusCreated, w.Body.String())
	}
	if len(fl.calls) != 2 {
		t.Fatalf("expected 2 launch calls (primary + request fallback), got %d", len(fl.calls))
	}
	if fl.calls[1].Browser != config.BrowserChrome {
		t.Fatalf("second call Browser = %q, want chrome (backup target uses chrome provider)", fl.calls[1].Browser)
	}

	instances := o.List()
	if len(instances) != 1 {
		t.Fatalf("expected 1 instance, got %d", len(instances))
	}
	if instances[0].Browser != config.BrowserChrome {
		t.Fatalf("internal Browser = %q, want chrome", instances[0].Browser)
	}
	var inst bridge.Instance
	if err := json.NewDecoder(w.Body).Decode(&inst); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if inst.FallbackFrom != "chrome-local" {
		t.Fatalf("FallbackFrom = %q, want chrome-local", inst.FallbackFrom)
	}
}

func TestHandleStartInstance_ConfigFallbackOrder_UsedWhenRequestImplicit(t *testing.T) {
	fastPolling(t)
	o := setupFallbackOrchestrator(t)
	fl := fakeLauncherForOrch(t, o, []scriptedOutcome{
		{target: "chrome-local", failReason: ReasonBinaryMissing},
		{target: "cloak-1", succeed: true},
	})

	// No browser in the request: operator-configured fallbackOrder applies.
	body := `{}`
	req := httptest.NewRequest(http.MethodPost, "/instances/start", strings.NewReader(body))
	w := httptest.NewRecorder()

	o.handleStartInstance(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d body=%s", w.Code, http.StatusCreated, w.Body.String())
	}
	if len(fl.calls) != 2 {
		t.Fatalf("expected 2 launch calls (primary + cfg fallback), got %d", len(fl.calls))
	}
	if fl.calls[1].Browser != config.BrowserCloak {
		t.Fatalf("second call Browser = %q, want cloak (from cfg.FallbackOrder)", fl.calls[1].Browser)
	}
}

func TestHandleStartInstance_ExplicitBrowser_NeverCrossProviderFallback(t *testing.T) {
	fastPolling(t)
	o := setupFallbackOrchestrator(t)
	fl := fakeLauncherForOrch(t, o, []scriptedOutcome{
		{target: "chrome-local", failReason: ReasonBinaryMissing},
		{target: "cloak-1", succeed: true},
	})

	// Explicit chrome request: config fallbackOrder (cloak-1) must NOT apply —
	// the user asked for chrome and must not silently get a cloak instance.
	// With no fallback chain, the launch takes the direct path: the fallback
	// planner (and with it any cross-provider attempt) is never engaged.
	body := `{"browser":"chrome"}`
	req := httptest.NewRequest(http.MethodPost, "/instances/start", strings.NewReader(body))
	w := httptest.NewRecorder()

	o.handleStartInstance(w, req)

	if len(fl.calls) != 0 {
		t.Fatalf("explicit request engaged the fallback planner (%d calls); cfg fallbackOrder must not apply", len(fl.calls))
	}
	if w.Code == http.StatusCreated {
		var inst bridge.Instance
		if err := json.NewDecoder(w.Body).Decode(&inst); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if inst.Browser != config.BrowserChrome {
			t.Fatalf("instance Browser = %q, want chrome (never a fallback provider)", inst.Browser)
		}
		if inst.FallbackFrom != "" {
			t.Fatalf("FallbackFrom = %q, want empty for explicit request", inst.FallbackFrom)
		}
	}
}

func TestHandleStartInstance_LegacyConfig_NoFallback(t *testing.T) {
	old := processAliveFunc
	processAliveFunc = func(pid int) bool { return pid > 0 }
	defer func() { processAliveFunc = old }()
	stubPortAvailability(t, func(int) bool { return true })

	o := NewOrchestratorWithRunner(t.TempDir(), &mockRunner{portAvail: true})
	o.fallbackLauncher = fakeLauncherFor(nil)

	req := httptest.NewRequest(http.MethodPost, "/instances/start", strings.NewReader(``))
	req.ContentLength = 0
	w := httptest.NewRecorder()

	o.handleStartInstance(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d body=%s", w.Code, http.StatusCreated, w.Body.String())
	}
}

func TestHandleStartInstance_Exhaustion_502(t *testing.T) {
	fastPolling(t)
	o := setupFallbackOrchestrator(t)
	_ = fakeLauncherForOrch(t, o, []scriptedOutcome{
		{target: "chrome-local", failReason: ReasonBinaryMissing},
		{target: "backup", failReason: ReasonStartupTimeout},
	})

	body := `{"browser":"chrome","fallbackTargets":["backup"]}`
	req := httptest.NewRequest(http.MethodPost, "/instances/start", strings.NewReader(body))
	w := httptest.NewRecorder()

	o.handleStartInstance(w, req)

	if w.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 body=%s", w.Code, w.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload["code"] != "browser_target_unavailable" {
		t.Fatalf("code = %v, want browser_target_unavailable; body=%s", payload["code"], w.Body.String())
	}
	details, ok := payload["details"].(map[string]any)
	if !ok {
		t.Fatalf("details missing; body=%s", w.Body.String())
	}
	attempts, ok := details["attempts"].([]any)
	if !ok {
		t.Fatalf("attempts missing in details; body=%s", w.Body.String())
	}
	if len(attempts) != 2 {
		t.Fatalf("attempts = %d, want 2", len(attempts))
	}
	got := make(map[string]string, len(attempts))
	for _, raw := range attempts {
		entry := raw.(map[string]any)
		got[entry["target"].(string)] = entry["reason"].(string)
	}
	if got["chrome-local"] != string(ReasonBinaryMissing) {
		t.Fatalf("chrome-local reason = %q, want %q", got["chrome-local"], ReasonBinaryMissing)
	}
	if got["backup"] != string(ReasonStartupTimeout) {
		t.Fatalf("backup reason = %q, want %q", got["backup"], ReasonStartupTimeout)
	}
}

func TestHandleLaunchByName_RequestFallbackTargets_Wins(t *testing.T) {
	fastPolling(t)
	o := setupFallbackOrchestrator(t)
	fl := fakeLauncherForOrch(t, o, []scriptedOutcome{
		{target: "chrome-local", failReason: ReasonBinaryMissing},
		{target: "backup", succeed: true},
	})

	body := `{"browser":"chrome","fallbackTargets":["backup"]}`
	req := httptest.NewRequest(http.MethodPost, "/instances/launch", strings.NewReader(body))
	w := httptest.NewRecorder()

	o.handleLaunchByName(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d body=%s", w.Code, http.StatusCreated, w.Body.String())
	}
	if len(fl.calls) != 2 {
		t.Fatalf("expected 2 launch calls, got %d", len(fl.calls))
	}
	if fl.calls[1].Browser != config.BrowserChrome {
		t.Fatalf("second call Browser = %q, want chrome (backup uses chrome provider)", fl.calls[1].Browser)
	}
}

func TestHandleLaunchByName_Exhaustion_502(t *testing.T) {
	fastPolling(t)
	o := setupFallbackOrchestrator(t)
	_ = fakeLauncherForOrch(t, o, []scriptedOutcome{
		{target: "chrome-local", failReason: ReasonBinaryMissing},
		{target: "cloak-1", failReason: ReasonStartupTimeout},
	})

	// Implicit request: the operator-configured fallback chain applies and
	// exhausting it yields the classified 502. (Explicit requests skip the
	// config chain entirely — see the NeverCrossProviderFallback test.)
	req := httptest.NewRequest(http.MethodPost, "/instances/launch", strings.NewReader(`{}`))
	w := httptest.NewRecorder()

	o.handleLaunchByName(w, req)

	if w.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "browser_target_unavailable") {
		t.Fatalf("body missing browser_target_unavailable code: %s", w.Body.String())
	}
}

// M1 regression: an explicit unknown browser on a legacy (no-targets) config
// must 400 instead of silently launching chrome via NormalizeBrowser coercion.
func TestHandleStartInstance_UnknownBrowser_LegacyConfig_400(t *testing.T) {
	old := processAliveFunc
	processAliveFunc = func(pid int) bool { return pid > 0 }
	defer func() { processAliveFunc = old }()
	stubPortAvailability(t, func(int) bool { return true })

	o := NewOrchestratorWithRunner(t.TempDir(), &mockRunner{portAvail: true})

	req := httptest.NewRequest(http.MethodPost, "/instances/start", strings.NewReader(`{"browser":"firefox"}`))
	w := httptest.NewRecorder()

	o.handleStartInstance(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "firefox") {
		t.Fatalf("error should name the unknown browser: %s", w.Body.String())
	}
}

// Known providers (any case) must still resolve on legacy configs.
func TestHandleStartInstance_KnownBrowser_LegacyConfig_OK(t *testing.T) {
	old := processAliveFunc
	processAliveFunc = func(pid int) bool { return pid > 0 }
	defer func() { processAliveFunc = old }()
	stubPortAvailability(t, func(int) bool { return true })

	o := NewOrchestratorWithRunner(t.TempDir(), &mockRunner{portAvail: true})

	req := httptest.NewRequest(http.MethodPost, "/instances/start", strings.NewReader(`{"browser":"chrome"}`))
	w := httptest.NewRecorder()

	o.handleStartInstance(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 body=%s", w.Code, w.Body.String())
	}
}

func startConflictOrchestrator(t *testing.T) *Orchestrator {
	t.Helper()
	old := processAliveFunc
	processAliveFunc = func(pid int) bool { return pid > 0 }
	t.Cleanup(func() { processAliveFunc = old })
	stubPortAvailability(t, func(int) bool { return true })
	baseDir := t.TempDir()
	o := NewOrchestratorWithRunner(baseDir, &mockRunner{portAvail: true})
	pm := profiles.NewProfileManager(baseDir)
	for _, name := range []string{"work", "play"} {
		if err := pm.CreateWithMeta(name, profiles.ProfileMeta{}); err != nil {
			t.Fatalf("CreateWithMeta(%s): %v", name, err)
		}
	}
	o.profiles = pm
	return o
}

func postStartInstance(t *testing.T, o *Orchestrator, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/instances/start", strings.NewReader(body))
	w := httptest.NewRecorder()
	o.handleStartInstance(w, req)
	return w
}

func decodeAlreadyRunning(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if w.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 body=%s", w.Code, w.Body.String())
	}
	var payload struct {
		Code    string         `json:"code"`
		Details map[string]any `json:"details"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode body: %v body=%s", err, w.Body.String())
	}
	if payload.Code != "instance_already_running" {
		t.Fatalf("code = %q, want instance_already_running body=%s", payload.Code, w.Body.String())
	}
	return payload.Details
}

func requireDetailsNameInstance(t *testing.T, details map[string]any, inst bridge.Instance) {
	t.Helper()
	if details["instanceId"] != inst.ID || details["url"] != inst.URL || details["port"] != inst.Port || details["profile"] != inst.ProfileName {
		t.Fatalf("details = %v, want instance %s at %s (port %s, profile %q)", details, inst.ID, inst.URL, inst.Port, inst.ProfileName)
	}
}

func TestHandleStartInstance_SecondStartOfRunningProfileNamesTheInstance(t *testing.T) {
	o := startConflictOrchestrator(t)
	if w := postStartInstance(t, o, `{"profileId":"work"}`); w.Code != http.StatusCreated {
		t.Fatalf("first start: status = %d body=%s", w.Code, w.Body.String())
	}
	listed := o.List()
	if len(listed) != 1 {
		t.Fatalf("instances = %d, want 1", len(listed))
	}

	details := decodeAlreadyRunning(t, postStartInstance(t, o, `{"profileId":"work"}`))

	requireDetailsNameInstance(t, details, listed[0])
	if details["status"] != listed[0].Status {
		t.Fatalf("status = %v, want %q", details["status"], listed[0].Status)
	}
}

func TestHandleStartByID_SecondStartReturnsTheSameConflict(t *testing.T) {
	o := startConflictOrchestrator(t)
	if w := postStartInstance(t, o, `{"profileId":"work"}`); w.Code != http.StatusCreated {
		t.Fatalf("first start: status = %d body=%s", w.Code, w.Body.String())
	}
	req := httptest.NewRequest(http.MethodPost, "/profiles/work/start", strings.NewReader(`{}`))
	req.SetPathValue("id", "work")
	w := httptest.NewRecorder()

	o.handleStartByID(w, req)

	requireDetailsNameInstance(t, decodeAlreadyRunning(t, w), o.List()[0])
}

func TestHandleStartInstance_PortClashNamesTheHoldingInstance(t *testing.T) {
	for _, tc := range []struct {
		name string
		port func(o *Orchestrator) string
	}{
		{"inside the allocator range", func(o *Orchestrator) string { return strconv.Itoa(o.ports().start + 2) }},
		{"outside the allocator range", func(o *Orchestrator) string { return "9999" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := startConflictOrchestrator(t)
			port := tc.port(o)
			if w := postStartInstance(t, o, `{"profileId":"work","port":"`+port+`"}`); w.Code != http.StatusCreated {
				t.Fatalf("first start: status = %d body=%s", w.Code, w.Body.String())
			}

			details := decodeAlreadyRunning(t, postStartInstance(t, o, `{"profileId":"play","port":"`+port+`"}`))

			requireDetailsNameInstance(t, details, o.List()[0])
		})
	}
}

func TestClassifyLaunchErrorLeavesConflictsToTheTypedError(t *testing.T) {
	if got := classifyLaunchError(fmt.Errorf("profile name cannot contain slashes")); got != http.StatusBadRequest {
		t.Fatalf("validation = %d, want 400", got)
	}
	if got := classifyLaunchError(fmt.Errorf("something already in use")); got != http.StatusInternalServerError {
		t.Fatalf("untyped conflict wording = %d, want 500", got)
	}
}

func TestInstanceHandlersDecideOnALockedCopyWhileStopRuns(t *testing.T) {
	backend, port := startLocalHTTPServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	o := NewOrchestrator(t.TempDir())
	o.client = backend.Client()
	const id = "inst_race"
	publish := func() {
		o.mu.Lock()
		o.instances[id] = &InstanceInternal{
			Instance: bridge.Instance{ID: id, Status: "running", Port: port},
			URL:      "http://localhost:" + port,
		}
		o.mu.Unlock()
	}

	stopped := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer close(stopped)
		for range 30 {
			publish()
			_ = o.Stop(id)
		}
	}()
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stopped:
				return
			default:
			}
			restart := httptest.NewRequest(http.MethodPost, "/instances/"+id+"/restart", nil)
			restart.SetPathValue("id", id)
			o.handleRestartByInstanceID(httptest.NewRecorder(), restart)

			proxied := httptest.NewRequest(http.MethodGet, "/instances/"+id+"/health", nil)
			proxied.SetPathValue("id", id)
			o.proxyToInstance(httptest.NewRecorder(), proxied)

			tabOpen := httptest.NewRequest(http.MethodPost, "/instances/"+id+"/tabs", strings.NewReader(`{}`))
			tabOpen.SetPathValue("id", id)
			o.handleInstanceTabOpen(httptest.NewRecorder(), tabOpen)
		}
	}()
	wg.Wait()
}

func TestHandleStartInstance_ForeignPortHolderIsAConflictNamingTheProcess(t *testing.T) {
	stubPortAvailability(t, func(int) bool { return true })
	o := NewOrchestratorWithRunner(t.TempDir(), &mockRunner{portInfo: PortInspection{PID: 4321, Command: "nginx"}})

	w := postStartInstance(t, o, `{"port":"9999"}`)

	if w.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 body=%s", w.Code, w.Body.String())
	}
	var payload struct {
		Code    string         `json:"code"`
		Details map[string]any `json:"details"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v body=%s", err, w.Body.String())
	}
	if payload.Code != "port_in_use" || payload.Details["port"] != "9999" || payload.Details["pid"] != float64(4321) || payload.Details["command"] != "nginx" {
		t.Fatalf("body = %s, want code port_in_use naming port 9999 held by pid 4321 (nginx)", w.Body.String())
	}
}
