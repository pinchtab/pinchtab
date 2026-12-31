package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

// setupConsoleCapture enables runtime domain and listens for console/exception events.
func (tm *TabManager) setupConsoleCapture(ctx context.Context, rawCDPID string) {
	if tm.logStore == nil {
		return
	}

	execContextSources := make(map[runtime.ExecutionContextID]string)
	var execContextMu sync.RWMutex

	// Browsers whose native stealth patches suppress Runtime domain events
	// (no CapRuntimeConsoleEvents) record through the Console domain side
	// session instead; the chromedp listener below must then stay silent so
	// the buffered replay Runtime.enable still emits is not double-recorded.
	recordViaRuntime := tm.runtimeConsoleEventsSupported()

	chromedp.ListenTarget(ctx, func(ev any) {
		switch ev := ev.(type) {
		case *runtime.EventExecutionContextCreated:
			if ev.Context == nil {
				return
			}
			execContextMu.Lock()
			execContextSources[ev.Context.ID] = executionContextSource(ev.Context)
			execContextMu.Unlock()

		case *runtime.EventExecutionContextDestroyed:
			execContextMu.Lock()
			delete(execContextSources, ev.ExecutionContextID)
			execContextMu.Unlock()

		case *runtime.EventExecutionContextsCleared:
			execContextMu.Lock()
			clear(execContextSources)
			execContextMu.Unlock()

		case *runtime.EventConsoleAPICalled:
			if !recordViaRuntime {
				return
			}
			msg := consoleMessage(ev.Args)

			var ts time.Time
			if ev.Timestamp != nil {
				ts = time.Time(*ev.Timestamp)
			} else {
				ts = time.Now()
			}

			source := stackTraceSource(ev.StackTrace)
			if source == "" {
				execContextMu.RLock()
				source = execContextSources[ev.ExecutionContextID]
				execContextMu.RUnlock()
			}
			if source == "" {
				source = strings.TrimSpace(ev.Context)
			}
			if isInternalConsoleSource(source) {
				return
			}

			tm.logStore.AddConsoleLog(rawCDPID, LogEntry{
				Timestamp: ts,
				Level:     string(ev.Type),
				Message:   msg,
				Source:    source,
			})

		case *runtime.EventExceptionThrown:
			if !recordViaRuntime {
				return
			}
			execContextMu.RLock()
			contextSource := execContextSources[ev.ExceptionDetails.ExecutionContextID]
			execContextMu.RUnlock()
			tm.recordRuntimeException(rawCDPID, ev, contextSource)
		}
	})

	// Enable the Runtime domain synchronously before returning. Doing this in
	// a detached goroutine raced page load: under CPU contention the page's
	// synchronous console.* calls fired before Runtime.enable landed, and
	// Chrome only dispatches consoleAPICalled events after the domain is
	// enabled — so early console/exception entries were silently dropped.
	// Bounded so a wedged target cannot stall tab creation.
	enableCtx, cancel := context.WithTimeout(ctx, runtimeEnableTimeout)
	defer cancel()
	_ = chromedp.Run(enableCtx, chromedp.ActionFunc(func(c context.Context) error {
		return runtime.Enable().Do(c)
	}))

	if !recordViaRuntime {
		go tm.runConsoleDomainFallback(ctx, rawCDPID)
	}
}

func consoleMessage(args []*runtime.RemoteObject) string {
	parts := make([]string, 0, len(args))
	for _, arg := range args {
		if arg != nil {
			parts = append(parts, formatConsoleArg(arg))
		}
	}
	return strings.Join(parts, " ")
}

func formatConsoleArg(arg *runtime.RemoteObject) string {
	switch {
	case arg.Type == runtime.TypeUndefined:
		return "undefined"
	case arg.Type == runtime.TypeString:
		var text string
		if err := json.Unmarshal(arg.Value, &text); err == nil {
			return text
		}
	case arg.UnserializableValue != "":
		return string(arg.UnserializableValue)
	}
	if arg.Preview != nil {
		return formatObjectPreview(arg.Preview)
	}
	if arg.Description != "" {
		return arg.Description
	}
	return string(arg.Value)
}

// Chrome's collapsed console line: one level deep, nested objects by their description.
func formatObjectPreview(preview *runtime.ObjectPreview) string {
	if preview.Type != runtime.TypeObject {
		return preview.Description
	}
	switch preview.Subtype {
	case runtime.SubtypeArray:
		items := make([]string, 0, len(preview.Properties)+1)
		for _, prop := range preview.Properties {
			items = append(items, formatPropertyPreview(prop))
		}
		return "[" + strings.Join(withOverflow(items, preview.Overflow), ", ") + "]"
	case "":
		items := make([]string, 0, len(preview.Properties)+1)
		for _, prop := range preview.Properties {
			items = append(items, prop.Name+": "+formatPropertyPreview(prop))
		}
		return "{" + strings.Join(withOverflow(items, preview.Overflow), ", ") + "}"
	default:
		return preview.Description
	}
}

func withOverflow(items []string, overflow bool) []string {
	if overflow {
		return append(items, "…")
	}
	return items
}

func formatPropertyPreview(prop *runtime.PropertyPreview) string {
	if prop.Type == runtime.TypeString {
		return "'" + prop.Value + "'"
	}
	return prop.Value
}

// runtimeEnableTimeout bounds the synchronous Runtime.enable in
// setupConsoleCapture; enabling normally takes a couple of milliseconds.
const runtimeEnableTimeout = 5 * time.Second

func (tm *TabManager) shouldEagerlyCaptureConsole() bool {
	if tm == nil || tm.config == nil {
		return true
	}
	return !strings.EqualFold(strings.TrimSpace(tm.config.StealthLevel), "full")
}

func (tm *TabManager) EnsureConsoleCapture(tabID string) {
	if tm == nil || tm.logStore == nil {
		return
	}

	tm.mu.Lock()
	entry := tm.tabs[tabID]
	if entry == nil && tabID == "" {
		entry = tm.tabs[tm.currentTab]
	}
	if entry == nil || entry.Ctx == nil || entry.ConsoleCaptureEnabled {
		tm.mu.Unlock()
		return
	}
	entry.ConsoleCaptureEnabled = true
	ctx := entry.Ctx
	rawCDPID := entry.CDPID
	tm.mu.Unlock()

	tm.setupConsoleCapture(ctx, rawCDPID)
}

func executionContextSource(ctx *runtime.ExecutionContextDescription) string {
	if ctx == nil {
		return ""
	}
	if source := strings.TrimSpace(ctx.Origin); source != "" {
		return source
	}
	return strings.TrimSpace(ctx.Name)
}

func (tm *TabManager) recordRuntimeException(rawCDPID string, ev *runtime.EventExceptionThrown, contextSource string) {
	msg := exceptionMessage(ev.ExceptionDetails)

	var ts time.Time
	if ev.Timestamp != nil {
		ts = time.Time(*ev.Timestamp)
	} else {
		ts = time.Now()
	}

	source := exceptionSource(ev.ExceptionDetails)
	if source == "" {
		source = contextSource
	}
	if isInternalConsoleSource(source) {
		return
	}

	stack := ""
	if ev.ExceptionDetails.Exception != nil {
		stack = ev.ExceptionDetails.Exception.Description
	}

	line, column := exceptionLocation(ev.ExceptionDetails)
	tm.logStore.AddErrorLog(rawCDPID, ErrorEntry{
		Timestamp: ts,
		Message:   msg,
		URL:       ev.ExceptionDetails.URL,
		Line:      line,
		Column:    column,
		Stack:     stack,
	})
}

func exceptionLocation(details *runtime.ExceptionDetails) (line, column int64) {
	if details == nil || (details.ScriptID == "" && strings.TrimSpace(details.URL) == "") {
		return 0, 0
	}
	return details.LineNumber + 1, details.ColumnNumber + 1
}

// V8 fills an Error's description with its whole stack, which the entry keeps
// in Stack; the message carries only its first line. A thrown primitive has no
// description, only a JSON value.
func exceptionMessage(details *runtime.ExceptionDetails) string {
	summary := ""
	if ex := details.Exception; ex != nil {
		summary, _, _ = strings.Cut(ex.Description, "\n")
		if summary == "" && len(ex.Value) > 0 {
			var value any
			if err := json.Unmarshal(ex.Value, &value); err == nil {
				summary = fmt.Sprint(value)
			}
		}
	}
	if summary == "" {
		return details.Text
	}
	return details.Text + ": " + summary
}

func exceptionSource(details *runtime.ExceptionDetails) string {
	if details == nil {
		return ""
	}
	if source := strings.TrimSpace(details.URL); source != "" {
		return source
	}
	return stackTraceSource(details.StackTrace)
}

func stackTraceSource(trace *runtime.StackTrace) string {
	for trace != nil {
		for _, frame := range trace.CallFrames {
			if frame == nil {
				continue
			}
			if source := strings.TrimSpace(frame.URL); source != "" {
				return source
			}
		}
		trace = trace.Parent
	}
	return ""
}

func isInternalConsoleSource(source string) bool {
	source = strings.TrimSpace(source)
	if source == "" {
		return false
	}

	lower := strings.ToLower(source)
	switch {
	case strings.HasPrefix(lower, "chrome-extension://"),
		strings.HasPrefix(lower, "edge-extension://"),
		strings.HasPrefix(lower, "moz-extension://"),
		strings.HasPrefix(lower, "safari-extension://"),
		strings.HasPrefix(lower, "devtools://"),
		strings.HasPrefix(lower, "chrome://"),
		strings.HasPrefix(lower, "about:"):
		return true
	}

	parsed, err := url.Parse(source)
	if err != nil {
		return false
	}
	switch strings.ToLower(parsed.Scheme) {
	case "chrome-extension", "edge-extension", "moz-extension", "safari-extension", "devtools", "chrome", "about":
		return true
	default:
		return false
	}
}
