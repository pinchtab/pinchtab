package actions

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/pinchtab/pinchtab/internal/cli/apiclient"
	"github.com/pinchtab/pinchtab/internal/cli/output"
	"github.com/spf13/cobra"
)

var waitConditionFlags = []string{"text", "not-text", "url", "load", "fn"}

func WaitArgs(cmd *cobra.Command, args []string) error {
	if err := cobra.MaximumNArgs(1)(cmd, args); err != nil {
		return err
	}
	var given []string
	if len(args) > 0 {
		given = append(given, strconv.Quote(args[0]))
	}
	for _, name := range waitConditionFlags {
		if value, _ := cmd.Flags().GetString(name); value != "" {
			given = append(given, "--"+name)
		}
	}
	if len(given) > 1 {
		return fmt.Errorf("wait takes one condition but got %s; pick one of <selector|ms>, --text, --not-text, --url, --load or --fn", strings.Join(given, ", "))
	}
	return nil
}

func Wait(client *http.Client, base, token string, args []string, cmd *cobra.Command) {
	body := map[string]any{}

	textFlag, _ := cmd.Flags().GetString("text")
	notTextFlag, _ := cmd.Flags().GetString("not-text")
	urlFlag, _ := cmd.Flags().GetString("url")
	loadFlag, _ := cmd.Flags().GetString("load")
	fnFlag, _ := cmd.Flags().GetString("fn")
	stateFlag, _ := cmd.Flags().GetString("state")
	tabID, _ := cmd.Flags().GetString("tab")

	// The server's /wait timeout is milliseconds. --timeout-ms is the canonical
	// flag; --timeout is the deprecated millisecond alias (cobra prints its
	// deprecation note on use). --timeout-ms wins when both are given.
	timeoutMs, _ := cmd.Flags().GetInt("timeout-ms")
	if timeoutMs == 0 {
		timeoutMs, _ = cmd.Flags().GetInt("timeout")
	}

	switch {
	case textFlag != "":
		body["text"] = textFlag
	case notTextFlag != "":
		body["notText"] = notTextFlag
	case urlFlag != "":
		body["url"] = urlFlag
	case loadFlag != "":
		body["load"] = loadFlag
	case fnFlag != "":
		body["fn"] = fnFlag
	case len(args) > 0:
		// Bare arg is overloaded: a number means a ms wait, anything else a selector.
		if ms, err := strconv.Atoi(args[0]); err == nil {
			body["ms"] = ms
		} else {
			body["selector"] = args[0]
			if stateFlag != "" {
				body["state"] = stateFlag
			}
		}
	default:
		fmt.Println("Usage: pinchtab wait <selector|ms> [--text|--not-text|--url|--load|--fn] [--timeout-ms ms] [--tab id]")
		return
	}

	if timeoutMs > 0 {
		body["timeout"] = timeoutMs
	}

	path := "/wait"
	if tabID != "" {
		path = "/tabs/" + tabID + "/wait"
	}

	result := apiclient.DoPost(client, base, token, path, body, apiclient.Quiet())

	jsonOutput, _ := cmd.Flags().GetBool("json")
	if jsonOutput {
		printIndented(result)
	}

	if waited, ok := result["waited"].(bool); ok && !waited {
		output.Error("wait", "timeout", output.ExitTimeout)
		return
	}
	if !jsonOutput {
		output.Success()
	}
}
