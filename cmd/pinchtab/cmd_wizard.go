package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/pinchtab/pinchtab/internal/cli"
	"github.com/pinchtab/pinchtab/internal/config"
	"github.com/pinchtab/pinchtab/internal/config/workflow"
)

// runSecurityWizard runs the interactive security setup wizard.
// isNew indicates a fresh install (full wizard) vs upgrade (migration notice).
// Returns true if the user completed setup, false if they cancelled.
func runSecurityWizard(cfg *config.FileConfig, configPath string, isNew bool) bool {
	interactive := isInteractiveTerminal()
	tokenGenerated, err := config.ProvisionFileToken(cfg, configPath)
	if errors.Is(err, config.ErrOperatorConfigToken) {
		tokenGenerated = false
	} else if err != nil {
		fmt.Fprintln(os.Stderr, cli.StyleStderr(cli.ErrorStyle, fmt.Sprintf("failed to generate auth token: %v", err)))
		return false
	}

	if !interactive {
		return runNonInteractiveSetup(cfg, configPath, isNew, tokenGenerated)
	}

	if isNew {
		return runFullWizard(cfg, configPath, tokenGenerated)
	}
	return runUpgradeNotice(cfg, configPath, tokenGenerated)
}

// A non-interactive start writes the config ONLY when a token had to be generated.
// Nothing else here is genuinely required: a config that loads, validates and already
// authenticates needs no rewrite, and stamping configVersion was never worth touching
// the user's file for — that stamp is what turned a plain `pinchtab server` into a
// silent whole-file rewrite. So an existing valid config is now left byte-identical and
// the banner stays quiet, since there is nothing to report and nothing was recorded.
func runNonInteractiveSetup(cfg *config.FileConfig, configPath string, isNew, tokenGenerated bool) bool {
	if !tokenGenerated {
		return true
	}

	if isNew {
		fmt.Println()
		fmt.Println(cli.StyleStdout(cli.HeadingStyle, "🛡️  Know your config"))
		fmt.Println()
		fmt.Println("   " + guardHeading(cfg))
		fmt.Printf("   Allowed domains: %s\n", styledDomains(cfg.Security.AllowedDomains))
		fmt.Println()
		fmt.Println("   Run " + cli.StyleStdout(cli.CommandStyle, "pinchtab security") + " to review all settings.")
		fmt.Println()
	} else {
		fmt.Println()
		fmt.Println(cli.StyleStdout(cli.HeadingStyle, "🛡️  Config updated to v"+config.CurrentConfigVersion))
		fmt.Println("   Run " + cli.StyleStdout(cli.CommandStyle, "pinchtab security") + " to review changes.")
		fmt.Println()
	}

	return recordConfigVersion(cfg, configPath, true, tokenGenerated)
}

func runFullWizard(cfg *config.FileConfig, configPath string, tokenGenerated bool) bool {
	fmt.Println()
	fmt.Println(cli.StyleStdout(cli.HeadingStyle, "🛡️  Know your config"))
	fmt.Println()
	fmt.Println("PinchTab ships with the strongest security defaults.")
	fmt.Println("Choose your security posture:")
	fmt.Println()
	printSeparator()

	fmt.Println()
	fmt.Println(cli.StyleStdout(cli.HeadingStyle, "1. Guard UP (recommended)"))
	fmt.Println(cli.StyleStdout(cli.MutedStyle, "Only sites running on this machine can be automated."))
	fmt.Println()
	printPosture(guardUpPosture)
	fmt.Println()

	fmt.Println(cli.StyleStdout(cli.HeadingStyle, "2. Guard DOWN (development)"))
	fmt.Println(cli.StyleStdout(cli.MutedStyle, "All features enabled, any site can be automated. Use for local dev only."))
	fmt.Println()
	printPosture(guardDownPosture)
	fmt.Println()
	printSeparator()
	fmt.Println()

	picked, err := promptSelect("Security posture", []menuOption{
		{label: "Guard UP — maximum security", value: "up"},
		{label: "Guard DOWN — development mode", value: "down"},
	})
	if err != nil {
		return false
	}

	switch picked {
	case "up":
		applyPosture(cfg, guardUpPosture)
	case "down":
		applyPosture(cfg, guardDownPosture)
	}

	printSeparator()
	fmt.Println()
	fmt.Println(cli.StyleStdout(cli.HeadingStyle, "Dashboard"))
	fmt.Println()
	loginURL := dashboardURL(cfg, "")
	fmt.Println(cli.StyleStdout(cli.CommandStyle, loginURL))
	if err := copyToClipboard(loginURL); err == nil {
		fmt.Println(cli.StyleStdout(cli.MutedStyle, "Copied to clipboard"))
	}
	fmt.Println()

	cfg.ConfigVersion = config.CurrentConfigVersion
	if tokenGenerated {
		fmt.Fprintf(os.Stderr, "pinchtab: generated server.token in %s\n", configPath)
	}
	if err := config.SaveFileConfig(cfg, configPath); err != nil {
		fmt.Fprintln(os.Stderr, cli.StyleStderr(cli.ErrorStyle, fmt.Sprintf("failed to save config: %v", err)))
		return false
	}

	fmt.Println(cli.StyleStdout(cli.SuccessStyle, "✓ Configuration complete — installing..."))
	fmt.Println(cli.StyleStdout(cli.MutedStyle, "For more configuration, visit the dashboard."))
	fmt.Println()
	return true
}

func runUpgradeNotice(cfg *config.FileConfig, configPath string, tokenGenerated bool) bool {
	fmt.Println()
	fmt.Println(cli.StyleStdout(cli.HeadingStyle, "🛡️  Config update (v"+config.CurrentConfigVersion+")"))
	fmt.Println()

	oldVersion := cfg.ConfigVersion
	if oldVersion == "" {
		oldVersion = "pre-0.8.0"
	}
	fmt.Printf("   Upgraded: %s → %s\n", oldVersion, config.CurrentConfigVersion)

	fmt.Println()
	fmt.Println("   Run " + cli.StyleStdout(cli.CommandStyle, "pinchtab security") + " to review all settings.")
	fmt.Println()

	return recordConfigVersion(cfg, configPath, false, tokenGenerated)
}

func guardHeading(cfg *config.FileConfig) string {
	runtime := &config.RuntimeConfig{}
	config.ApplyFileConfigToRuntime(runtime, cfg)
	if len(cli.RecommendedSecurityDefaultLines(runtime)) == 0 {
		return "Guard: UP (maximum security)"
	}
	return "Guard: default — browsing is unrestricted; run " +
		cli.StyleStdout(cli.CommandStyle, "pinchtab security up") + " to restrict it to this machine"
}

// securityPosture is the single source of truth for a wizard security choice:
// both the printed summary (printPosture) and the saved config (applyPosture) are
// derived from it, so they cannot drift.
type securityPosture struct {
	allowEvaluate   bool
	allowDownload   bool
	allowCookies    bool
	allowUpload     bool
	allowMacro      bool
	allowScreencast bool
	idpiOn          bool     // drives IDPI Enabled/StrictMode/ScanContent/WrapContent
	allowedDomains  []string // nil → "all"
	bind            string   // "" → leave Server.Bind unchanged
}

var guardUpPosture = recommendedPosture()

func recommendedPosture() securityPosture {
	fc := &config.FileConfig{}
	workflow.ApplyRecommendedSecurityDefaults(fc)
	return securityPosture{
		allowEvaluate:   boolValue(fc.Security.AllowEvaluate),
		allowDownload:   boolValue(fc.Security.AllowDownload),
		allowCookies:    boolValue(fc.Security.AllowCookies),
		allowUpload:     boolValue(fc.Security.AllowUpload),
		allowMacro:      boolValue(fc.Security.AllowMacro),
		allowScreencast: boolValue(fc.Security.AllowScreencast),
		idpiOn:          fc.Security.EffectiveIDPI().Enabled,
		allowedDomains:  fc.Security.AllowedDomains,
		bind:            fc.Server.Bind,
	}
}

var guardDownPosture = securityPosture{
	allowEvaluate:   true,
	allowDownload:   true,
	allowCookies:    true,
	allowUpload:     true,
	allowMacro:      true,
	allowScreencast: true,
	idpiOn:          false,
	allowedDomains:  nil,
	bind:            "",
}

func boolPtr(b bool) *bool { return &b }

func boolValue(b *bool) bool { return b != nil && *b }

func applyPosture(cfg *config.FileConfig, p securityPosture) {
	cfg.Security.AllowEvaluate = boolPtr(p.allowEvaluate)
	cfg.Security.AllowDownload = boolPtr(p.allowDownload)
	cfg.Security.AllowCookies = boolPtr(p.allowCookies)
	cfg.Security.AllowUpload = boolPtr(p.allowUpload)
	cfg.Security.AllowMacro = boolPtr(p.allowMacro)
	cfg.Security.AllowScreencast = boolPtr(p.allowScreencast)
	idpi := cfg.Security.EffectiveIDPI()
	idpi.Enabled = p.idpiOn
	idpi.StrictMode = p.idpiOn
	idpi.ScanContent = p.idpiOn
	idpi.WrapContent = p.idpiOn
	cfg.Security.IDPI = &idpi
	cfg.Security.AllowedDomains = append([]string(nil), p.allowedDomains...)
	if p.bind != "" {
		cfg.Server.Bind = p.bind
	}
}

func printPosture(p securityPosture) {
	printSetting("domains", styledDomains(p.allowedDomains))
	printSetting("evaluate", styledToggle(p.allowEvaluate))
	printSetting("download", styledToggle(p.allowDownload))
	printSetting("upload", styledToggle(p.allowUpload))
	printSetting("macros", styledToggle(p.allowMacro))
	printSetting("screencast", styledToggle(p.allowScreencast))
	printSetting("IDPI", styledIDPI(p.idpiOn))
}

func styledToggle(allowed bool) string {
	if allowed {
		return cli.StyleStdout(cli.WarningStyle, "enabled")
	}
	return cli.StyleStdout(cli.SuccessStyle, "disabled")
}

func styledIDPI(on bool) string {
	if on {
		return cli.StyleStdout(cli.SuccessStyle, "strict")
	}
	return cli.StyleStdout(cli.WarningStyle, "off")
}

func styledDomains(domains []string) string {
	if len(domains) == 0 {
		return cli.StyleStdout(cli.WarningStyle, "all")
	}
	return cli.StyleStdout(cli.ValueStyle, strings.Join(domains, ", "))
}

func printSeparator() {
	fmt.Println(cli.StyleStdout(cli.MutedStyle, strings.Repeat("━", 50)))
}

func printSetting(name, value string) {
	fmt.Printf("  %-12s %s\n", name+":", value)
}

func dashboardURL(cfg *config.FileConfig, path string) string {
	host := orDefault(cfg.Server.Bind, "127.0.0.1")
	port := orDefault(cfg.Server.Port, "9867")
	return fmt.Sprintf("http://%s:%s%s", host, port, path)
}

func orDefault(val, fallback string) string {
	if val == "" {
		return fallback
	}
	return val
}

// recordConfigVersion is the only write a plain `pinchtab server` start performs. It
// exists to stamp configVersion (plus any token ProvisionFileToken generated), and it used
// to be silent and to marshal the whole defaults-populated struct — which is how a
// 50-byte config became a 3.8kB frozen snapshot of one build's defaults. SaveFileConfig
// now writes only changed keys; announce says it out loud on the startup path, where
// nothing else tells the user their file was touched.
//
// The error is reported rather than discarded either way: a config the user marked
// read-only must not be replaced, and swallowing EACCES here is what made that silent.
func recordConfigVersion(cfg *config.FileConfig, configPath string, announce, tokenGenerated bool) bool {
	cfg.ConfigVersion = config.CurrentConfigVersion
	switch {
	case announce && tokenGenerated:
		fmt.Fprintf(os.Stderr, "pinchtab: recording configVersion %s and a generated server.token in %s\n", config.CurrentConfigVersion, configPath)
	case announce:
		fmt.Fprintf(os.Stderr, "pinchtab: recording configVersion %s in %s\n", config.CurrentConfigVersion, configPath)
	case tokenGenerated:
		fmt.Fprintf(os.Stderr, "pinchtab: generated server.token in %s\n", configPath)
	}
	if err := config.SaveFileConfig(cfg, configPath); err != nil {
		fmt.Fprintln(os.Stderr, cli.StyleStderr(cli.ErrorStyle, fmt.Sprintf("pinchtab: could not record configVersion in %s: %v", configPath, err)))
		return false
	}
	return true
}
