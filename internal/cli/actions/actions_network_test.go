package actions

import (
	"net/url"
	"testing"

	"github.com/spf13/cobra"
)

func TestNetworkClearPreservesExplicitTab(t *testing.T) {
	m := newMockServer()
	defer m.close()

	cmd := &cobra.Command{}
	cmd.Flags().String("tab", "", "")
	_ = cmd.Flags().Set("tab", "tab-target")
	NetworkClear(m.server.Client(), m.base(), "", cmd)

	if m.lastPath != "/network/clear" || m.lastQuery != "tabId=tab-target" {
		t.Fatalf("network clear request = %s?%s, want /network/clear?tabId=tab-target", m.lastPath, m.lastQuery)
	}
}

func TestEmptyNetworkMessageNamesFiltersWhenSet(t *testing.T) {
	if got := emptyNetworkMessage(url.Values{"limit": {"5"}}); got != "No requests captured" {
		t.Errorf("unfiltered = %q", got)
	}
	for _, key := range []string{"filter", "method", "status", "type"} {
		if got := emptyNetworkMessage(url.Values{key: {"x"}}); got != "No requests match the filters" {
			t.Errorf("%s set = %q", key, got)
		}
	}
}
