package report

import (
	"sort"
	"strings"

	"github.com/pinchtab/pinchtab/internal/config"
	"github.com/pinchtab/pinchtab/internal/config/workflow"
	"github.com/pinchtab/pinchtab/internal/routes"
)

// capabilityDisableLines is the one owner of the "disable capability X" recommendation
// lines, derived from the canonical capability table rather than restated: a ninth
// capability appears here — and in the sensitive-endpoints recommendation that reuses
// these lines — with no edit. Sorted so the report output is stable.
func capabilityDisableLines() []string {
	lines := make([]string, 0)
	for cap := range routes.CapabilityEndpoints() {
		meta, ok := routes.Meta(cap)
		if !ok {
			continue
		}
		lines = append(lines, meta.Setting+" = false")
	}
	sort.Strings(lines)
	return lines
}

func ApplyRecommendedSecurityDefaults(fc *config.FileConfig) {
	workflow.ApplyRecommendedSecurityDefaults(fc)
}

func applyRecommendedSecurityDefaults(fc *config.FileConfig) {
	ApplyRecommendedSecurityDefaults(fc)
}

func RestoreSecurityDefaults() (string, bool, error) {
	return workflow.RestoreSecurityDefaults()
}

func restoreSecurityDefaults() (string, bool, error) {
	return RestoreSecurityDefaults()
}

func RecommendedSecurityDefaultLines(cfg *config.RuntimeConfig) []string {
	posture := AssessSecurityPosture(cfg)
	capabilityLines := capabilityDisableLines()
	defaults := config.DefaultFileConfig()
	bindLine := "server.bind = " + defaults.Server.Bind
	attachLines := []string{
		"security.attach.enabled = false",
		"security.attach.allowHosts = " + strings.Join(defaults.Security.Attach.AllowHosts, ","),
		"security.attach.allowSchemes = ws,wss",
	}
	idpiLines := []string{
		"security.idpi.enabled = true",
		"security.allowedDomains = " + strings.Join(workflow.RecommendedAllowedDomains(), ","),
		"security.idpi.strictMode = true",
		"security.idpi.scanContent = true",
		"security.idpi.wrapContent = true",
	}
	ordered := append([]string{bindLine}, capabilityLines...)
	ordered = append(ordered, attachLines...)
	ordered = append(ordered, idpiLines...)
	needed := make(map[string]bool, len(ordered))
	mark := func(lines ...string) {
		for _, line := range lines {
			needed[line] = true
		}
	}

	for _, check := range posture.Checks {
		if check.Passed {
			continue
		}
		switch check.ID {
		case "bind_loopback":
			mark(bindLine)
		case "sensitive_endpoints_disabled":
			mark(capabilityLines...)
		case "attach_disabled", "attach_local_only":
			mark(attachLines...)
		case "idpi_whitelist_scoped", "idpi_strict_mode", "idpi_content_protection":
			mark(idpiLines...)
		}
	}

	lines := make([]string, 0, len(needed))
	for _, line := range ordered {
		if needed[line] {
			lines = append(lines, line)
		}
	}
	return lines
}
