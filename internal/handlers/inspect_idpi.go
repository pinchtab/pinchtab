package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"unicode"

	"github.com/pinchtab/pinchtab/internal/httpx"
	"golang.org/x/net/html"
)

// scanInspectContentForIDPI runs the IDPI prompt-injection scan over the page
// content the inspect family returns.
//
// /text, /snapshot, /find, /pdf, /scrape and /capture all pass page-derived
// content through the scanner. /html and /styles did not, which left the
// scanner trivially bypassable: on a page whose text /text refuses with a 403,
// asking for the markup instead returned the same payload verbatim, with no
// scan, no advisory header, and no trust-boundary notice.
//
// Scans without wrapping, matching scanFindCorpusForIDPI. Wrapping raw markup
// in the trust-boundary markers would leave the html field unparseable for
// callers that hand it to an HTML parser, and blocking plus the advisory
// headers are the half that closes the bypass. In strict mode a detected threat
// blocks the request (writes HTTP 403 and returns blocked=true); otherwise the
// response headers and the returned warning carry the advisory. A no-op
// (returns "", false) when IDPI content scanning is disabled.
func (h *Handlers) scanInspectContentForIDPI(w http.ResponseWriter, kind inspectKind, corpus string) (warning string, blocked bool) {
	if !h.Config.IDPI.Enabled || !h.Config.IDPI.ScanContent {
		return "", false
	}
	if strings.TrimSpace(corpus) == "" {
		return "", false
	}

	result := h.ContentGuard.ScanOnly(corpus)
	if result.Blocked {
		httpx.Error(w, http.StatusForbidden,
			fmt.Errorf("%s blocked by IDPI scanner: %s%s", kind, result.BlockReason, idpiScannerHint()))
		return "", true
	}
	result.SetHeaders(w)
	return result.Warning, false
}

// inspectScanCorpus returns the page-derived text an inspect response would
// disclose, or "" for the kinds that disclose none.
//
// /title and /url are deliberately excluded. Both are already carried in the
// header line of a /snapshot response, which is scanned, and blocking a request
// for the current URL would break navigation bookkeeping for a payload the
// caller can neither read at length nor act on.
func inspectScanCorpus(kind inspectKind, payload inspectPayload) string {
	switch kind {
	case inspectKindHTML:
		return htmlScanCorpus(payload.HTML)
	case inspectKindStyles:
		return styleValuesCorpus(payload.Styles)
	default:
		return ""
	}
}

// htmlScanCorpus keeps what a reader of /html can be steered by: visible text,
// readable attribute values and comments. Tag names, style bodies, script code,
// base64 data: URLs and browser-consumed attributes trip the engine's gibberish
// and entropy heuristics without carrying instructions.
func htmlScanCorpus(markup string) string {
	z := html.NewTokenizer(strings.NewReader(markup))
	var sb strings.Builder
	var skipText, jsonText bool
	appendLine := func(text string) {
		if text = strings.TrimSpace(text); text != "" {
			sb.WriteString(text)
			sb.WriteByte('\n')
		}
	}
	for {
		switch z.Next() {
		case html.ErrorToken:
			return sb.String()
		case html.TextToken:
			switch {
			case skipText:
			case jsonText:
				appendLine(jsonStringValues(z.Text()))
			default:
				appendLine(string(z.Text()))
			}
		case html.CommentToken:
			appendLine(string(z.Text()))
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			var scriptType string
			for hasAttr {
				var key, val []byte
				key, val, hasAttr = z.TagAttr()
				if string(key) == "type" {
					scriptType = string(val)
				}
				if string(key) == "class" {
					appendLine(proseClassTokens(string(val)))
				} else if !isBrowserConsumedAttribute(string(key)) && !isBase64DataURL(val) {
					appendLine(string(val))
				}
			}
			skipText = hasBrowserConsumedBody(string(name), scriptType)
			jsonText = string(name) == "script" && isJSONScriptType(scriptType)
		case html.EndTagToken:
			skipText, jsonText = false, false
		}
	}
}

// Hashes, CSP nonces and inline style declarations are consumed by the
// browser whole; a reader is steered by none of them.
func isBrowserConsumedAttribute(key string) bool {
	switch strings.ToLower(key) {
	case "integrity", "nonce", "style", "type":
		return true
	}
	return false
}

// A class attribute mixes prose a reader sees with hashed CSS-module and
// utility tokens; a word is letters alone in lower, Capitalised or UPPER case.
func proseClassTokens(val string) string {
	var words []string
	for _, token := range strings.Fields(val) {
		if isWord(token) {
			words = append(words, token)
		}
	}
	return strings.Join(words, " ")
}

func isWord(token string) bool {
	for _, r := range token {
		if !unicode.IsLetter(r) {
			return false
		}
	}
	rest := strings.TrimLeftFunc(token, unicode.IsUpper)
	return token == "" || rest == strings.ToLower(rest) || token == strings.ToUpper(token)
}

// A base64 data: URL is opaque bytes; a plain one is readable text and stays in.
func isBase64DataURL(val []byte) bool {
	header, _, ok := strings.Cut(strings.ToLower(string(val)), ",")
	return ok && strings.HasPrefix(header, "data:") && strings.HasSuffix(header, ";base64")
}

// A script whose type the browser neither runs nor consumes is a data block,
// so its body is prose or JSON a reader of /html sees like any other text.
func hasBrowserConsumedBody(element, scriptType string) bool {
	switch element {
	case "style":
		return true
	case "script":
		return isBrowserConsumedScriptType(scriptType)
	}
	return false
}

func scriptMIME(scriptType string) string {
	mime, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(scriptType)), ";")
	return strings.TrimSpace(mime)
}

// A JSON data block's keys, braces, quotes and URL identifiers are structure a
// reader never reads as words; only its prose string values can carry an
// instruction.
func isJSONScriptType(scriptType string) bool {
	mime := scriptMIME(scriptType)
	return mime == "application/json" || strings.HasSuffix(mime, "+json")
}

func jsonStringValues(body []byte) string {
	var doc any
	if err := json.Unmarshal(body, &doc); err != nil {
		return string(body)
	}
	var values []string
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			if !isAbsoluteURL(v) {
				values = append(values, v)
			}
		case []any:
			for _, item := range v {
				walk(item)
			}
		case map[string]any:
			keys := make([]string, 0, len(v))
			for k := range v {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				walk(v[k])
			}
		}
	}
	walk(doc)
	return strings.Join(values, "\n")
}

func isAbsoluteURL(v string) bool {
	for i := 0; i < len(v); i++ {
		if v[i] < 0x21 || v[i] > 0x7e {
			return false
		}
	}
	parsed, err := url.Parse(v)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != ""
}

func isBrowserConsumedScriptType(scriptType string) bool {
	mime := scriptMIME(scriptType)
	switch mime {
	case "", "module", "importmap", "speculationrules":
		return true
	}
	_, subtype, ok := strings.Cut(mime, "/")
	if !ok {
		return false
	}
	return strings.Contains(subtype, "javascript") || strings.Contains(subtype, "ecmascript") ||
		subtype == "jscript" || subtype == "livescript"
}

// styleValuesCorpus flattens computed style values into a scannable corpus.
// Property names are fixed CSS identifiers and cannot carry a payload; the
// values can, via content: strings and url() targets.
func styleValuesCorpus(styles map[string]any) string {
	if len(styles) == 0 {
		return ""
	}
	keys := make([]string, 0, len(styles))
	for k := range styles {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var sb strings.Builder
	for _, k := range keys {
		if v, ok := styles[k].(string); ok && v != "" {
			sb.WriteString(v)
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}
