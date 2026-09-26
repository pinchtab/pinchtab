package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/pinchtab/pinchtab/internal/cli/apiclient"
	"github.com/spf13/cobra"
)

var clipboardCmd = &cobra.Command{
	Use:   "clipboard",
	Short: "Clipboard operations",
	Long: `Read and write the server-side clipboard. It is a store on the server, not the
page's: copy events in the page do not reach it and Ctrl+V does not read it. Use
'clipboard paste' to put the stored text into the focused element of a tab.`,
}

var clipboardReadCmd = &cobra.Command{
	Use:   "read",
	Short: "Read clipboard text",
	Run: func(cmd *cobra.Command, args []string) {
		runCLI(func(rt cliRuntime) {
			clipboardRead(rt.client, rt.base, rt.token, jsonFlag(cmd))
		})
	},
}

var clipboardWriteCmd = &cobra.Command{
	Use:   "write <text>",
	Short: "Write text to clipboard",
	Args:  cobra.MinimumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		runCLI(func(rt cliRuntime) {
			clipboardWrite(rt.client, rt.base, rt.token, args, jsonFlag(cmd))
		})
	},
}

var clipboardCopyCmd = &cobra.Command{
	Use:   "copy <text>",
	Short: "Copy text to clipboard (alias for write)",
	Args:  cobra.MinimumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		runCLI(func(rt cliRuntime) {
			clipboardWrite(rt.client, rt.base, rt.token, args, jsonFlag(cmd))
		})
	},
}

var clipboardPasteCmd = &cobra.Command{
	Use:   "paste",
	Short: "Paste the stored text into the tab's focused element",
	Run: func(cmd *cobra.Command, args []string) {
		runCLI(func(rt cliRuntime) {
			clipboardPaste(rt.client, rt.base, rt.token, stringFlag(cmd, "tab"), jsonFlag(cmd))
		})
	},
}

func clipboardRead(client *http.Client, base, token string, jsonOutput bool) {
	if jsonOutput {
		apiclient.DoGet(client, base, token, "/clipboard/read", nil)
		return
	}
	result := apiclient.DoGetRaw(client, base, token, "/clipboard/read", nil)
	if result == nil {
		fmt.Fprintln(os.Stderr, "Failed to read clipboard")
		os.Exit(1)
	}

	var resp struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(result, &resp); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to parse response: %v\n", err)
		os.Exit(1)
	}

	fmt.Println(resp.Text)
}

func clipboardPaste(client *http.Client, base, token, tabID string, jsonOutput bool) {
	body := map[string]any{}
	if tabID != "" {
		body["tabId"] = tabID
	}
	status, raw, result := apiclient.DoPostWithStatus(client, base, token, "/clipboard/paste", body)
	if status == http.StatusConflict {
		fmt.Fprintln(os.Stderr, "Nothing is focused in the tab: click or focus a field, then paste again")
		os.Exit(1)
	}
	if status >= http.StatusBadRequest || result == nil {
		fmt.Fprintf(os.Stderr, "Failed to paste clipboard: %s\n", strings.TrimSpace(string(raw)))
		os.Exit(1)
	}
	if jsonOutput {
		fmt.Println(string(raw))
		return
	}
	fmt.Printf("Pasted %v bytes into tab %v\n", result["length"], result["tabId"])
}

func clipboardWrite(client *http.Client, base, token string, args []string, jsonOutput bool) {
	body := map[string]any{"text": joinArgs(args)}
	if jsonOutput {
		apiclient.DoPost(client, base, token, "/clipboard/write", body)
		return
	}
	if apiclient.DoPost(client, base, token, "/clipboard/write", body, apiclient.Quiet()) != nil {
		fmt.Println("Clipboard updated")
	}
}

func init() {
	addJSONFlag(clipboardReadCmd, clipboardWriteCmd, clipboardCopyCmd, clipboardPasteCmd)
}

func joinArgs(args []string) string {
	if len(args) == 0 {
		return ""
	}
	out := args[0]
	for _, arg := range args[1:] {
		out += " " + arg
	}
	return out
}

func jsonFlag(cmd *cobra.Command) bool {
	value, _ := cmd.Flags().GetBool("json")
	return value
}
