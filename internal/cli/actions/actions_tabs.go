package actions

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/pinchtab/pinchtab/internal/cli"
	"github.com/pinchtab/pinchtab/internal/cli/apiclient"
	"github.com/pinchtab/pinchtab/internal/cli/output"
	"github.com/spf13/cobra"
)

type listedTab struct {
	ID      string `json:"id"`
	URL     string `json:"url"`
	Title   string `json:"title"`
	Current bool   `json:"current"`
}

type tabList struct {
	Tabs            []listedTab `json:"tabs"`
	HiddenTransient int         `json:"hiddenTransient"`
}

func decodeTabList(body []byte) (tabList, error) {
	var list tabList
	err := json.Unmarshal(body, &list)
	return list, err
}

// TabList lists all open tabs.
func TabList(client *http.Client, base, token string, cmd *cobra.Command) {
	jsonOutput, _ := cmd.Flags().GetBool("json")
	if jsonOutput {
		apiclient.DoGet(client, base, token, "/tabs", nil)
		return
	}

	body := apiclient.DoGetRaw(client, base, token, "/tabs", nil)
	list, err := decodeTabList(body)
	if err != nil {
		fmt.Println(string(body))
		return
	}
	for _, tab := range list.Tabs {
		prefix := ""
		if tab.Current {
			prefix = "*"
		}
		fmt.Printf("%s%s\t%s\t%s\n", prefix, tab.ID, tab.URL, tab.Title)
	}
	if list.HiddenTransient > 0 {
		fmt.Fprintf(os.Stderr, "%d blank or internal tab(s) hidden (such as about:blank)\n", list.HiddenTransient)
	}
}

// TabClose closes a tab by ID.
func TabClose(client *http.Client, base, token string, tabID string, cmd *cobra.Command) {
	jsonOutput, _ := cmd.Flags().GetBool("json")
	if jsonOutput {
		apiclient.DoPost(client, base, token, "/close", map[string]any{"tabId": tabID})
		return
	}

	apiclient.DoPost(client, base, token, "/close", map[string]any{"tabId": tabID}, apiclient.Quiet())
	output.Success()
}

// TabFocus switches to a tab by ID, making it the active tab
// for subsequent commands.
func TabFocus(client *http.Client, base, token string, tabID string, cmd *cobra.Command) string {
	resolvedTabID, err := resolveTabReference(client, base, token, tabID)
	if err != nil {
		cli.Fatal("%v", err)
	}

	jsonOutput, _ := cmd.Flags().GetBool("json")
	if jsonOutput {
		result := apiclient.DoPost(client, base, token, "/tab", map[string]any{
			"action": "focus",
			"tabId":  resolvedTabID,
		})
		if tid, ok := result["tabId"].(string); ok && tid != "" {
			return tid
		}
		return resolvedTabID
	}

	result := apiclient.DoPost(client, base, token, "/tab", map[string]any{
		"action": "focus",
		"tabId":  resolvedTabID,
	}, apiclient.Quiet())

	if tid, ok := result["tabId"].(string); ok && tid != "" {
		output.Value(tid)
		return tid
	}
	output.Value(resolvedTabID)
	return resolvedTabID
}

// TabHandoff pauses automation on a tab for manual operator intervention.
func TabHandoff(client *http.Client, base, token, tabID, reason string, timeoutMS int, cmd *cobra.Command) {
	body := map[string]any{}
	if reason != "" {
		body["reason"] = reason
	}
	if timeoutMS > 0 {
		body["timeoutMs"] = timeoutMS
	}
	jsonOutput, _ := cmd.Flags().GetBool("json")
	if jsonOutput {
		apiclient.DoPost(client, base, token, fmt.Sprintf("/tabs/%s/handoff", tabID), body)
		return
	}
	apiclient.DoPost(client, base, token, fmt.Sprintf("/tabs/%s/handoff", tabID), body, apiclient.Quiet())
	output.Value("paused")
	if reason != "" {
		output.Hint(fmt.Sprintf("reason: %s", reason))
	}
}

// TabResume resumes automation on a tab after manual intervention.
func TabResume(client *http.Client, base, token, tabID, status string, cmd *cobra.Command) {
	body := map[string]any{}
	if status != "" {
		body["status"] = status
	}
	jsonOutput, _ := cmd.Flags().GetBool("json")
	if jsonOutput {
		apiclient.DoPost(client, base, token, fmt.Sprintf("/tabs/%s/resume", tabID), body)
		return
	}
	apiclient.DoPost(client, base, token, fmt.Sprintf("/tabs/%s/resume", tabID), body, apiclient.Quiet())
	output.Value("resumed")
}

// TabHandoffStatus shows whether a tab is in paused_handoff or active state.
func TabHandoffStatus(client *http.Client, base, token, tabID string, cmd *cobra.Command) {
	jsonOutput, _ := cmd.Flags().GetBool("json")
	if jsonOutput {
		apiclient.DoGet(client, base, token, fmt.Sprintf("/tabs/%s/handoff", tabID), nil)
		return
	}
	body := apiclient.DoGetRaw(client, base, token, fmt.Sprintf("/tabs/%s/handoff", tabID), nil)
	var result map[string]any
	if err := json.Unmarshal(body, &result); err != nil {
		fmt.Println(string(body))
		return
	}
	status, _ := result["status"].(string)
	output.Value(status)
	if reason, ok := result["reason"].(string); ok && reason != "" {
		output.Hint(fmt.Sprintf("reason: %s", reason))
	}
}
