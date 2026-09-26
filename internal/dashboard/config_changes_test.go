package dashboard

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pinchtab/pinchtab/internal/config"
	"github.com/pinchtab/pinchtab/internal/srccensus"
)

// The fields are derived by reflection rather than named, so a slice added to
// SecurityConfig later inherits the check.
func TestSensitiveConfigChangesIgnoresAbsentVersusEmptyContainers(t *testing.T) {
	current := config.DefaultFileConfig()
	next := current

	emptied := emptyContainerFields(t, reflect.ValueOf(&next.Security).Elem(), "security")
	emptied = append(emptied, emptyContainerFields(t, reflect.ValueOf(&next.Browser).Elem(), "browser")...)
	if len(emptied) == 0 {
		t.Fatal("no slice or map field found under the sections that gate elevation, so this guard checked nothing")
	}
	t.Logf("emptied %d container fields: %v", len(emptied), emptied)

	changes := sensitiveConfigChanges(&current, &next)
	if changes.requiresElevation {
		t.Errorf("sensitiveConfigChanges() demands elevation for %v, but only absent-versus-empty containers differ: %v", changes.names, emptied)
	}
}

func TestRestartReasonsIncludeStateDirAndDerivedProfilesDir(t *testing.T) {
	boot := config.DefaultFileConfig()
	boot.Server.StateDir = filepath.Join(t.TempDir(), "old")
	boot.Profiles.BaseDir = ""
	api := newConfigAPIForTest(config.Load(), nil, nil, nil, nil, "test", time.Now())
	api.boot = boot

	next := boot
	next.Server.StateDir = filepath.Join(t.TempDir(), "new")
	reasons := api.restartReasonsFor(next)
	for _, want := range []string{"Server state directory (server.stateDir)", "Profiles directory"} {
		if !containsString(reasons, want) {
			t.Errorf("restartReasonsFor() = %v, want %q", reasons, want)
		}
	}
}

func TestRestartReasonsOmitStateDirWhenUnchanged(t *testing.T) {
	boot := config.DefaultFileConfig()
	boot.Server.StateDir = filepath.Join(t.TempDir(), "state")
	api := newConfigAPIForTest(config.Load(), nil, nil, nil, nil, "test", time.Now())
	api.boot = boot

	if reasons := api.restartReasonsFor(boot); containsString(reasons, "Server state directory (server.stateDir)") {
		t.Fatalf("restartReasonsFor() = %v, unexpectedly reports unchanged state dir", reasons)
	}
}

type configSectionDisposition string

const (
	configAppliesLive  configSectionDisposition = "applies live"
	configNeedsRestart configSectionDisposition = "needs restart"
	configIsInert      configSectionDisposition = "deliberately inert"
)

type configSectionCensusRow struct {
	disposition configSectionDisposition
	evidence    string
	mutate      func(*config.FileConfig)
	wantReason  string
}

// fileConfigSectionCensus is the review point for PUT /api/config semantics.
// Live rows are published by persistAndApply through NextRuntimeConfig; restart
// rows name a representative frozen setting whose clause is exercised below;
// the two metadata fields are persisted but intentionally have no runtime effect.
// Profiles.BaseDir is the only effective section value derived from another
// section: when empty it follows Server.StateDir. effectiveProfilesDir is therefore
// deliberately part of the restart check instead of comparing the literal fields.
var fileConfigSectionCensus = map[string]configSectionCensusRow{
	"Schema":           {configIsInert, "$schema is editor metadata only", nil, ""},
	"ConfigVersion":    {configIsInert, "configVersion selects file compatibility while loading", nil, ""},
	"Server":           {configNeedsRestart, "listener and state stores are constructed at boot", func(c *config.FileConfig) { c.Server.StateDir += "-moved" }, "Server state directory (server.stateDir)"},
	"Browser":          {configNeedsRestart, "bridge handlers read the boot copy (handlers.New) for the browser version, targets and proxy", func(c *config.FileConfig) { c.Browser.BrowserVersion = "999" }, "Browser settings (browser): running instances keep the old value until restarted"},
	"InstanceDefaults": {configNeedsRestart, "bridge handlers read the boot copy for the user agent, animations, capture activation, tab policy and stealth level", func(c *config.FileConfig) { c.InstanceDefaults.StealthLevel = "full" }, "Stealth level"},
	"Security": {configNeedsRestart, "the front-door security policy is assembled at boot", func(c *config.FileConfig) {
		c.Security.AllowedDomains = append(c.Security.AllowedDomains, "census.invalid")
	}, "Security policy"},
	"Profiles":      {configNeedsRestart, "profile storage is opened at boot", func(c *config.FileConfig) { c.Profiles.BaseDir += "-moved" }, "Profiles directory"},
	"MultiInstance": {configNeedsRestart, "routing strategy and restart supervisor are constructed at boot", func(c *config.FileConfig) { c.MultiInstance.Strategy = "explicit" }, "Routing strategy"},
	"Timeouts":      {configNeedsRestart, "bridge handlers read the boot copy for the action timeout", func(c *config.FileConfig) { c.Timeouts.ActionSec += 7 }, "Timeouts (timeouts): running instances keep the old value until restarted"},
	"Scheduler":     {configAppliesLive, "ApplyRuntimeConfig updates the orchestrator scheduler", nil, ""},
	"Observability": {configAppliesLive, "activity consumers resolve the published runtime config", nil, ""},
	"Sessions":      {configNeedsRestart, "enabling the agent route family requires boot-time route registration", func(c *config.FileConfig) { enabled := true; c.Sessions.Agent.Enabled = &enabled }, "Agent sessions"},
	"AutoSolver":    {configNeedsRestart, "bridge handlers read the boot copy for every solver setting", func(c *config.FileConfig) { attempts := 9; c.AutoSolver.MaxAttempts = &attempts }, "Auto-solver (autoSolver): running instances keep the old value until restarted"},
	"Browsers":      {configNeedsRestart, "bridge handlers read the boot copy for the default and available providers", func(c *config.FileConfig) { c.Browsers.Default = "cloak" }, "Browser providers (browsers): running instances keep the old value until restarted"},
}

func TestEveryFileConfigSectionHasAnEffectiveDisposition(t *testing.T) {
	typ := reflect.TypeOf(config.FileConfig{})
	seen := make(map[string]bool, typ.NumField())
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		seen[field.Name] = true
		row, ok := fileConfigSectionCensus[field.Name]
		if !ok {
			t.Errorf("FileConfig.%s is unclassified: add it to fileConfigSectionCensus as live, restart-required, or deliberately inert; an unclassified section can make PUT /api/config report an unapplied save as applied", field.Name)
			continue
		}
		if row.evidence == "" {
			t.Errorf("FileConfig.%s has no evidence for its %q classification", field.Name, row.disposition)
		}
		switch row.disposition {
		case configAppliesLive, configIsInert:
			if row.mutate != nil || row.wantReason != "" {
				t.Errorf("FileConfig.%s is %q but declares a restart mutation/reason", field.Name, row.disposition)
			}
		case configNeedsRestart:
			if row.mutate == nil || row.wantReason == "" {
				t.Errorf("FileConfig.%s is restart-required but does not exercise a reason clause", field.Name)
			}
		default:
			t.Errorf("FileConfig.%s has unknown disposition %q", field.Name, row.disposition)
		}
	}
	for name := range fileConfigSectionCensus {
		if !seen[name] {
			t.Errorf("fileConfigSectionCensus contains %q, which is no longer a FileConfig field; update the census with the type", name)
		}
	}
}

func TestEveryRestartRequiredConfigSectionHasAWorkingClause(t *testing.T) {
	for name, row := range fileConfigSectionCensus {
		if row.disposition != configNeedsRestart {
			continue
		}
		t.Run(name, func(t *testing.T) {
			boot := config.DefaultFileConfig()
			// The sessions clause is directional, so establish its disabled boot state.
			if name == "Sessions" {
				disabled := false
				boot.Sessions.Agent.Enabled = &disabled
			}
			next := boot
			row.mutate(&next)

			api := newConfigAPIForTest(config.Load(), nil, nil, nil, nil, "test", time.Now())
			api.boot = boot
			if reasons := api.restartReasonsFor(next); !containsString(reasons, row.wantReason) {
				t.Fatalf("restartReasonsFor() = %v, want %q for FileConfig.%s; its frozen setting would otherwise be saved and reported applied", reasons, row.wantReason, name)
			}
		})
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestSensitiveConfigChangesStillReportsARealSecurityEdit(t *testing.T) {
	current := config.DefaultFileConfig()
	next := current
	next.Security.AllowedDomains = append(append([]string(nil), current.Security.AllowedDomains...), "example.com")

	changes := sensitiveConfigChanges(&current, &next)
	if !changes.requiresElevation {
		t.Fatal("sensitiveConfigChanges() allows an allowlist edit without elevation")
	}
	if len(changes.names) != 1 || changes.names[0] != "security" {
		t.Fatalf("changes.names = %v, want [security]", changes.names)
	}
}

func TestSameConfigSectionTreatsUnmarshalableValuesAsChanged(t *testing.T) {
	if sameConfigSection(func() {}, func() {}) {
		t.Error("sameConfigSection() reports two unmarshalable values as equal; a section it cannot read must reach the elevation gate")
	}
}

func TestRestartReasonsIgnoreAbsentVersusEmptyContainers(t *testing.T) {
	boot := config.DefaultFileConfig()
	api := newConfigAPIForTest(config.Load(), nil, nil, nil, nil, "test", time.Now())
	api.boot = boot

	next := boot
	if len(emptyContainerFields(t, reflect.ValueOf(&next.Security).Elem(), "security")) == 0 {
		t.Fatal("no slice or map field found under SecurityConfig, so this guard checked nothing")
	}

	for _, reason := range api.restartReasonsFor(next) {
		if reason == "Security policy" {
			t.Error("restartReasonsFor() demands a restart for Security policy, but only absent-versus-empty containers differ")
		}
	}
}

func emptyContainerFields(t *testing.T, v reflect.Value, path string) []string {
	t.Helper()

	var touched []string
	switch v.Kind() {
	case reflect.Slice:
		if v.IsNil() && v.CanSet() {
			v.Set(reflect.MakeSlice(v.Type(), 0, 0))
			touched = append(touched, path)
		}
	case reflect.Map:
		if v.IsNil() && v.CanSet() {
			v.Set(reflect.MakeMap(v.Type()))
			touched = append(touched, path)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			field := v.Type().Field(i)
			if !field.IsExported() {
				continue
			}
			touched = append(touched, emptyContainerFields(t, v.Field(i), path+"."+jsonFieldName(field))...)
		}
	case reflect.Ptr:
		if !v.IsNil() {
			touched = append(touched, emptyContainerFields(t, v.Elem(), path)...)
		}
	}
	return touched
}

func jsonFieldName(field reflect.StructField) string {
	tag := field.Tag.Get("json")
	for i := range len(tag) {
		if tag[i] == ',' {
			tag = tag[:i]
			break
		}
	}
	if tag == "" || tag == "-" {
		return field.Name
	}
	return tag
}

func TestEmptyContainerFieldsKeepsTheJSONDocumentIdentical(t *testing.T) {
	before := config.DefaultFileConfig()
	after := before
	if len(emptyContainerFields(t, reflect.ValueOf(&after.Security).Elem(), "security")) == 0 {
		t.Fatal("no container field emptied, so the other guards in this file check nothing")
	}

	left, err := json.Marshal(before.Security)
	if err != nil {
		t.Fatalf("Marshal(before): %v", err)
	}
	right, err := json.Marshal(after.Security)
	if err != nil {
		t.Fatalf("Marshal(after): %v", err)
	}
	if string(left) != string(right) {
		t.Fatalf("emptying nil containers changed the JSON document, so these fixtures differ in settings and not only in representation:\n%s\n%s", left, right)
	}
}

func TestRestartReasonsNameTheSectionRunningInstancesKeep(t *testing.T) {
	cases := map[string]struct {
		mutate func(*config.FileConfig)
		want   string
	}{
		"autosolver":     {func(c *config.FileConfig) { on := true; c.AutoSolver.Enabled = &on }, "Auto-solver (autoSolver)"},
		"action timeout": {func(c *config.FileConfig) { c.Timeouts.ActionSec += 7 }, "Timeouts (timeouts)"},
		"user agent":     {func(c *config.FileConfig) { c.InstanceDefaults.UserAgent = "census/1" }, "Instance defaults (instanceDefaults)"},
		"screencast":     {func(c *config.FileConfig) { on := true; c.Security.AllowScreencast = &on }, "Security policy"},
		"upload":         {func(c *config.FileConfig) { on := true; c.Security.AllowUpload = &on }, "Security policy"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			boot := config.DefaultFileConfig()
			next := boot
			tc.mutate(&next)
			api := newConfigAPIForTest(config.Load(), nil, nil, nil, nil, "test", time.Now())
			api.boot = boot

			reasons := api.restartReasonsFor(next)

			if !slices.ContainsFunc(reasons, func(r string) bool { return strings.HasPrefix(r, tc.want) }) {
				t.Fatalf("restartReasonsFor() = %v, want a reason starting %q: the save would be reported applied while running instances keep the old value", reasons, tc.want)
			}
		})
	}
}

// Every field the bridge handlers read from their boot RuntimeConfig, keyed to the
// FileConfig section the loader fills it from (internal/config/config_load.go
// applyFileConfig). A section named here must be restart-required in
// fileConfigSectionCensus, or exempted below with the front-door path that
// applies it live.
var runtimeReadSections = map[string]string{
	"StateDir": "Server", "Port": "Server",
	"ActionTimeout":     "Timeouts",
	"AutoSolver":        "AutoSolver",
	"BrowsersAvailable": "Browsers", "DefaultBrowser": "Browsers",
	"Targets":   "Browser",
	"UserAgent": "InstanceDefaults", "NoAnimations": "InstanceDefaults", "CaptureAllowActivation": "InstanceDefaults", "TabLifecyclePolicy": "InstanceDefaults",
	"IDPI": "Security", "AllowedDomains": "Security", "AllowScreencast": "Security", "AllowCookies": "Security", "AllowUpload": "Security",
	"AllowMacro": "Security", "AllowEvaluate": "Security", "AllowDownload": "Security", "AllowStateExport": "Security", "AllowNetworkIntercept": "Security",
	"AllowMemory": "Security", "AllowClipboard": "Security", "MaxRedirects": "Security", "StateEncryptionKey": "Security", "DownloadAllowedDomains": "Security",
	"EffectiveUploadMaxTotalBytes": "Security", "EffectiveUploadMaxRequestBytes": "Security", "EffectiveUploadMaxFiles": "Security",
	"EffectiveUploadMaxFileBytes": "Security", "EffectiveMemorySnapshotMaxBytes": "Security", "EffectiveDownloadMaxBytes": "Security",
}

var liveRuntimeReads = map[string]string{}

func TestEveryHandlerConfigReadIsFlaggedOrExempted(t *testing.T) {
	handlersDir := filepath.Join("..", "handlers")
	fields := map[string][]string{}
	fset := token.NewFileSet()
	for _, src := range srccensus.Tree(t, handlersDir, 20) {
		file, err := parser.ParseFile(fset, src.Path, src.Text, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", src.Name, err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			sel, ok := node.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			parent, ok := sel.X.(*ast.SelectorExpr)
			if !ok || parent.Sel.Name != "Config" {
				return true
			}
			if _, isIdent := parent.X.(*ast.Ident); !isIdent {
				return true
			}
			pos := fset.Position(sel.Pos())
			fields[sel.Sel.Name] = append(fields[sel.Sel.Name], filepath.Base(pos.Filename)+":"+itoa(pos.Line))
			return true
		})
	}
	if len(fields) == 0 {
		t.Fatalf("no <ident>.Config.<Field> reads found under %s; the census is vacuous", handlersDir)
	}
	for _, field := range slices.Sorted(maps.Keys(fields)) {
		if why, ok := liveRuntimeReads[field]; ok {
			if why == "" {
				t.Errorf("RuntimeConfig.%s is exempted with no justification", field)
			}
			continue
		}
		section, ok := runtimeReadSections[field]
		if !ok {
			t.Errorf("RuntimeConfig.%s is read by handlers at %v but runtimeReadSections has no row: map it to its FileConfig section or exempt it with the front-door path that applies it live", field, fields[field][:1])
			continue
		}
		if row := fileConfigSectionCensus[section]; row.disposition != configNeedsRestart {
			t.Errorf("RuntimeConfig.%s is read by handlers from their boot copy, but FileConfig.%s is %q: a dashboard save of it would be reported applied while running instances keep the old value", field, section, row.disposition)
		}
	}
	for field := range runtimeReadSections {
		if _, read := fields[field]; !read {
			t.Errorf("runtimeReadSections lists RuntimeConfig.%s, which handlers no longer read", field)
		}
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
