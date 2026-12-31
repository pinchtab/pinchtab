package actions

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

const routeRulesPayload = `{"tabId":"t1","rules":[{"pattern":"api/users","action":"fulfill","body":"{\"ok\":true}","contentType":"application/json","status":200},{"pattern":"*.png","action":"abort"}]}`

func networkRulesCommand(tab string) *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Flags().String("tab", "", "")
	cmd.Flags().Bool("json", false, "")
	_ = cmd.Flags().Set("tab", tab)
	return cmd
}

func TestNetworkRulesListsEveryRuleWithItsAction(t *testing.T) {
	m := newMockServer()
	defer m.close()
	m.responses["GET /tabs/t1/network/route"] = mockResponse{statusCode: 200, body: routeRulesPayload}

	out := captureStdout(t, func() {
		NetworkRules(m.server.Client(), m.base(), "", networkRulesCommand("t1"))
	})
	if m.lastMethod != "GET" || m.lastPath != "/tabs/t1/network/route" {
		t.Fatalf("listed via %s %s, want GET /tabs/t1/network/route", m.lastMethod, m.lastPath)
	}
	for _, want := range []string{"api/users (fulfill)", "*.png (abort)"} {
		if !strings.Contains(out, want) {
			t.Errorf("listing %q does not carry %q; a reader must tell a fulfill from an abort", out, want)
		}
	}
}

func TestNetworkRulesOnATabWithNoRulesAnswersNone(t *testing.T) {
	m := newMockServer()
	defer m.close()
	m.responses["GET /tabs/t1/network/route"] = mockResponse{statusCode: 200, body: `{"tabId":"t1","rules":[]}`}

	out := captureStdout(t, func() {
		NetworkRules(m.server.Client(), m.base(), "", networkRulesCommand("t1"))
	})
	if !strings.Contains(out, "no interception rules") {
		t.Fatalf("an empty listing must say none, got %q", out)
	}
}

func TestNetworkRulesPrintsOneFormOnly(t *testing.T) {
	m := newMockServer()
	defer m.close()
	m.responses["GET /tabs/t1/network/route"] = mockResponse{statusCode: 200, body: routeRulesPayload}

	plain := captureStdout(t, func() {
		NetworkRules(m.server.Client(), m.base(), "", networkRulesCommand("t1"))
	})
	if strings.Contains(plain, `"rules"`) {
		t.Fatalf("default listing must not also carry the JSON reply, got %q", plain)
	}

	cmd := networkRulesCommand("t1")
	_ = cmd.Flags().Set("json", "true")
	asJSON := captureStdout(t, func() {
		NetworkRules(m.server.Client(), m.base(), "", cmd)
	})
	if strings.Count(asJSON, "api/users") != 1 || strings.Contains(asJSON, "api/users (fulfill)") {
		t.Fatalf("--json must print the reply exactly once, got %q", asJSON)
	}
}

func TestNetworkUnroutePrintsOnlyTheRemovedCount(t *testing.T) {
	m := newMockServer()
	defer m.close()
	m.responses["DELETE /tabs/t1/network/route"] = mockResponse{statusCode: 200, body: `{"tabId":"t1","removed":2}`}

	out := captureStdout(t, func() {
		NetworkUnroute(m.server.Client(), m.base(), "", networkRulesCommand("t1"), "*.png")
	})
	if out != "removed 2 route(s)\n" {
		t.Fatalf("stdout must be the removed line alone, got %q", out)
	}
	if m.lastQuery != "pattern=%2A.png" {
		t.Fatalf("removal sent query %q, want the pattern", m.lastQuery)
	}
}
