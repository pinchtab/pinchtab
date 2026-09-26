package mcp

import "github.com/mark3labs/mcp-go/mcp"

type toolClass int

const (
	readOnlyTool toolClass = iota
	nonDestructiveTool
	destructiveTool
)

// A tool that can submit a form, delete a record or buy something stays destructive
// even though most of its calls are harmless: clients auto-approve anything marked
// otherwise, and the hint must cover the worst call, not the typical one.
var toolClasses = map[string]toolClass{
	"pinchtab_health":           readOnlyTool,
	"pinchtab_list_tabs":        readOnlyTool,
	"pinchtab_snapshot":         readOnlyTool,
	"pinchtab_get_text":         readOnlyTool,
	"pinchtab_find":             readOnlyTool,
	"pinchtab_screenshot":       readOnlyTool,
	"pinchtab_pdf":              readOnlyTool,
	"pinchtab_capture":          readOnlyTool,
	"pinchtab_console":          readOnlyTool,
	"pinchtab_errors":           readOnlyTool,
	"pinchtab_network":          readOnlyTool,
	"pinchtab_network_detail":   readOnlyTool,
	"pinchtab_network_rules":    readOnlyTool,
	"pinchtab_cookies":          readOnlyTool,
	"pinchtab_a11y_audit":       readOnlyTool,
	"pinchtab_memory":           readOnlyTool,
	"pinchtab_memory_compare":   readOnlyTool,
	"pinchtab_handoff_status":   readOnlyTool,
	"pinchtab_extract":          readOnlyTool,
	"pinchtab_navigate":         nonDestructiveTool,
	"pinchtab_back":             nonDestructiveTool,
	"pinchtab_forward":          nonDestructiveTool,
	"pinchtab_reload":           nonDestructiveTool,
	"pinchtab_hover":            nonDestructiveTool,
	"pinchtab_focus":            nonDestructiveTool,
	"pinchtab_scroll":           nonDestructiveTool,
	"pinchtab_scroll_into_view": nonDestructiveTool,
	"pinchtab_frame":            nonDestructiveTool,
	"pinchtab_record":           nonDestructiveTool,
	"pinchtab_handoff":          nonDestructiveTool,
	"pinchtab_resume":           nonDestructiveTool,
	"pinchtab_connect_profile":  nonDestructiveTool,
	"pinchtab_scrape":           nonDestructiveTool,
	"pinchtab_memory_snapshot":  nonDestructiveTool,
	"pinchtab_click":            destructiveTool,
	"pinchtab_fill":             destructiveTool,
	"pinchtab_check":            destructiveTool,
	"pinchtab_uncheck":          destructiveTool,
	"pinchtab_type":             destructiveTool,
	"pinchtab_key":              destructiveTool,
	"pinchtab_select":           destructiveTool,
	"pinchtab_dialog":           destructiveTool,
	"pinchtab_eval":             destructiveTool,
	"pinchtab_close_tab":        destructiveTool,
	"pinchtab_cookies_set":      destructiveTool,
	"pinchtab_cookies_delete":   destructiveTool,
	"pinchtab_network_clear":    destructiveTool,
	"pinchtab_network_route":    destructiveTool,
	"pinchtab_network_unroute":  destructiveTool,
	"pinchtab_wait":             destructiveTool,
}

func annotateTools(tools []mcp.Tool) []mcp.Tool {
	for i := range tools {
		if class, ok := toolClasses[tools[i].Name]; ok {
			class.annotate(&tools[i].Annotations)
		}
	}
	return tools
}

func (c toolClass) annotate(a *mcp.ToolAnnotation) {
	a.ReadOnlyHint = mcp.ToBoolPtr(c == readOnlyTool)
	a.DestructiveHint = mcp.ToBoolPtr(c == destructiveTool)
	a.IdempotentHint = mcp.ToBoolPtr(c == readOnlyTool)
}
