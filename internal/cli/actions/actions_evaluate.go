package actions

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/pinchtab/pinchtab/internal/cli/apiclient"
	"github.com/pinchtab/pinchtab/internal/cli/output"
	"github.com/spf13/cobra"
)

func Evaluate(client *http.Client, base, token string, args []string, cmd *cobra.Command) {
	body := map[string]any{"expression": strings.Join(args, " ")}
	if awaitPromise, _ := cmd.Flags().GetBool("await-promise"); awaitPromise {
		body["awaitPromise"] = true
	}
	tabID, _ := cmd.Flags().GetString("tab")
	path := "/evaluate"
	if tabID != "" {
		path = "/tabs/" + tabID + "/evaluate"
	}

	jsonOutput, _ := cmd.Flags().GetBool("json")
	if jsonOutput {
		apiclient.DoPost(client, base, token, path, body)
		return
	}

	result := apiclient.DoPost(client, base, token, path, body, apiclient.Quiet())
	printEvalResult(result)
	// A Promise returned without --await-promise prints {} on stdout; the hint on
	// stderr keeps stdout parseable while telling the caller why it was empty.
	if hint, ok := result["hint"].(string); ok && hint != "" {
		output.Hint(hint)
	}
}

func printEvalResult(result map[string]any) {
	if result["type"] == "undefined" {
		fmt.Println("undefined")
		return
	}
	if result["subtype"] == "node" {
		fmt.Printf("<node %v>\n", result["description"])
		return
	}
	val, ok := result["result"]
	if !ok {
		return
	}
	switch v := val.(type) {
	case string, float64, bool:
		fmt.Println(v)
	case nil:
		fmt.Println("null")
	default:
		if data, err := json.Marshal(v); err == nil {
			fmt.Println(string(data))
		} else {
			fmt.Println(v)
		}
	}
	if result["unserializable"] == true {
		output.Hint(fmt.Sprintf("%v is an unserializable JS value, not a string", val))
	}
}
