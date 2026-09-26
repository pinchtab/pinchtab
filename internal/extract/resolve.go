package extract

import (
	"context"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/pinchtab/pinchtab/internal/bridge/observe"
	"github.com/pinchtab/pinchtab/internal/semdesc"
	"github.com/pinchtab/semantic"
)

const (
	reasonNoMatch         = "no_match"
	reasonLabelOnly       = "label_only"
	reasonNotNumeric      = "not_numeric"
	reasonNotBoolean      = "not_boolean"
	reasonRefNotFound     = "ref_not_found"
	reasonScopeNotFound   = "scope_not_found"
	reasonNoRepeatedGroup = "no_repeated_group"
	reasonTooFewItems     = "too_few_items"
)

const (
	sourceValue   = "value"
	sourceText    = "text"
	sourceName    = "name"
	sourceChecked = "checked"
	sourceHint    = "hint"
)

const (
	defaultThreshold = 0.3
	defaultMaxItems  = 100
)

type Options struct {
	Threshold       float64
	LexicalWeight   float64
	EmbeddingWeight float64
	MaxItems        int
	Matcher         semantic.ElementMatcher
	ctx             context.Context
}

type FieldResult struct {
	Ref        string       `json:"ref,omitempty"`
	Score      float64      `json:"score"`
	Confidence string       `json:"confidence"`
	Source     string       `json:"source,omitempty"`
	Reason     string       `json:"reason,omitempty"`
	Items      []ItemResult `json:"items,omitempty"`
	Truncated  bool         `json:"truncated,omitempty"`
}

type ItemResult struct {
	Ref    string                 `json:"ref"`
	Fields map[string]FieldResult `json:"fields"`
}

type Result struct {
	Data    map[string]any         `json:"data"`
	Fields  map[string]FieldResult `json:"fields"`
	Missing []string               `json:"missing"`
}

type view struct {
	nodes []observe.A11yNode
	descs []semantic.ElementDescriptor
	index map[string]int
}

func newView(ordered []observe.A11yNode) view {
	index := make(map[string]int, len(ordered))
	for i, n := range ordered {
		index[n.Ref] = i
	}
	return view{nodes: ordered, descs: semdesc.Build(ordered), index: index}
}

func (v view) node(ref string) (observe.A11yNode, bool) {
	i, ok := v.index[ref]
	if !ok {
		return observe.A11yNode{}, false
	}
	return v.nodes[i], true
}

var (
	defaultMatcherOnce sync.Once
	defaultMatcher     semantic.ElementMatcher
)

func sharedMatcher() semantic.ElementMatcher {
	defaultMatcherOnce.Do(func() {
		defaultMatcher = semantic.NewCombinedMatcher(semantic.NewHashingEmbedder(128))
	})
	return defaultMatcher
}

func Resolve(schema Schema, nodes []observe.A11yNode, opts Options) Result {
	return ResolveContext(context.Background(), schema, nodes, opts)
}

func ResolveContext(ctx context.Context, schema Schema, nodes []observe.A11yNode, opts Options) Result {
	opts.ctx = ctx
	if opts.Threshold <= 0 {
		opts.Threshold = defaultThreshold
	}
	if opts.MaxItems <= 0 {
		opts.MaxItems = defaultMaxItems
	}
	if opts.Matcher == nil {
		opts.Matcher = sharedMatcher()
	}
	v := newView(canonicalOrder(nodes))
	if schema.scope.kind != targetNone {
		node, fr, ok := matchTarget(schema.scope, "", v, opts)
		if !ok {
			return unresolvedScope(schema, fr)
		}
		v = v.subtree(v.index[node.Ref])
	}
	return resolveObject(schema, v, opts)
}

func unresolvedScope(schema Schema, fr FieldResult) Result {
	fr.Reason = reasonScopeNotFound
	result := Result{Data: map[string]any{}, Fields: map[string]FieldResult{}}
	for _, prop := range schema.Properties {
		result.Fields[prop.Name] = fr
		if prop.Required {
			result.Missing = append(result.Missing, prop.Name)
		}
	}
	return result
}

func resolveObject(schema Schema, v view, opts Options) Result {
	result := Result{
		Data:   map[string]any{},
		Fields: map[string]FieldResult{},
	}
	for _, prop := range schema.Properties {
		var (
			fr    FieldResult
			value any
			ok    bool
		)
		if prop.Type == TypeArray {
			fr, value, ok = resolveArray(prop, v, opts)
		} else {
			fr, value, ok = resolveField(prop, v, opts)
		}
		result.Fields[prop.Name] = fr
		if ok {
			result.Data[prop.Name] = value
		} else if prop.Required {
			result.Missing = append(result.Missing, prop.Name)
		}
	}
	sort.Strings(result.Missing)
	return result
}

func resolveField(prop Property, v view, opts Options) (FieldResult, any, bool) {
	node, fr, ok := matchTarget(prop.hint, fieldQuery(prop), v, opts)
	if !ok {
		return fr, nil, false
	}

	if isLabel(node, prop.Name) {
		values := v.valueSiblings(node, prop.Name)
		if len(values) == 0 {
			fr.Reason = reasonLabelOnly
			return fr, nil, false
		}
		node = v.nodes[values[0]]
		fr.Ref = node.Ref
		value, source, ok := coerce(prop.Type, node, v.joinedText(values), sourceText)
		return finishField(fr, prop.Type, value, source, ok)
	}

	value, source, ok := readValue(prop.Type, node)
	return finishField(fr, prop.Type, value, source, ok)
}

func finishField(fr FieldResult, t Type, value any, source string, ok bool) (FieldResult, any, bool) {
	fr.Source = source
	if !ok {
		fr.Reason = coercionReason(t)
		return fr, nil, false
	}
	return fr, value, true
}

func isLabel(node observe.A11yNode, field string) bool {
	if node.Checked != "" || strings.TrimSpace(node.Value) != "" {
		return false
	}
	raw, _ := rawValue(node)
	text := strings.TrimSpace(raw)
	if text == "" {
		return false
	}
	return strings.HasSuffix(text, ":") || isHeaderRole(node) || sameWords(text, field)
}

func isHeaderRole(node observe.A11yNode) bool {
	switch node.Role {
	case "term", "rowheader", "columnheader":
		return true
	}
	return node.Tag == "dt" || node.Tag == "th"
}

// The matched node may be the StaticText inside a dt or th; the siblings that carry
// the value follow the outermost wrapper that says nothing more than the label.
func (v view) labelSubject(node observe.A11yNode) observe.A11yNode {
	i := v.index[node.Ref]
	for {
		parent, ok := v.parent(i)
		if !ok || !v.wrapsLabel(parent, i) {
			return v.nodes[i]
		}
		i = parent
	}
}

func (v view) wrapsLabel(parent, child int) bool {
	p := v.nodes[parent]
	return p.Role != "listitem" && sameText(p, v.nodes[child])
}

func sameText(a, b observe.A11yNode) bool {
	ra, _ := rawValue(a)
	rb, _ := rawValue(b)
	return sameWords(ra, rb)
}

func (v view) parent(i int) (int, bool) {
	for j := i - 1; j >= 0; j-- {
		if v.nodes[j].Depth < v.nodes[i].Depth {
			return j, true
		}
	}
	return 0, false
}

// A bare text label shares its row with its values (SKU: <b>AB-1</b> kg), so every
// same-depth sibling up to the next label belongs to it. A label that is its own
// block (<p>Color:</p>, <dt>) owns only the block that follows, or each dd after a dt.
func (v view) valueSiblings(matched observe.A11yNode, field string) []int {
	label := v.labelSubject(matched)
	inline := label.Ref == matched.Ref && matched.Tag == ""
	var values []int
	for i := v.index[label.Ref] + 1; i < len(v.nodes); i++ {
		n := v.nodes[i]
		if n.Depth < label.Depth || (n.Depth == label.Depth && isLabel(n, field)) {
			break
		}
		if n.Depth != label.Depth {
			continue
		}
		if !inline && len(values) > 0 && (label.Tag != "dt" || n.Tag != "dd") {
			break
		}
		if strings.TrimSpace(v.text(i)) != "" {
			values = append(values, i)
		}
	}
	return values
}

func (v view) text(i int) string {
	if raw, _ := rawValue(v.nodes[i]); strings.TrimSpace(raw) != "" {
		return raw
	}
	var parts []string
	for j := i + 1; j < len(v.nodes) && v.nodes[j].Depth > v.nodes[i].Depth; j++ {
		raw, _ := rawValue(v.nodes[j])
		if strings.TrimSpace(raw) == "" {
			continue
		}
		parts = append(parts, strings.TrimSpace(raw))
		j = v.lastDescendant(j)
	}
	return strings.Join(parts, " ")
}

func (v view) lastDescendant(i int) int {
	for i+1 < len(v.nodes) && v.nodes[i+1].Depth > v.nodes[i].Depth {
		i++
	}
	return i
}

func (v view) joinedText(indexes []int) string {
	parts := make([]string, 0, len(indexes))
	for _, i := range indexes {
		parts = append(parts, strings.TrimSpace(v.text(i)))
	}
	return strings.Join(parts, " ")
}

func sameWords(a, b string) bool {
	return b != "" && strings.EqualFold(strings.Join(words(a), ""), strings.Join(words(b), ""))
}

func matchTarget(tg target, fallbackQuery string, v view, opts Options) (observe.A11yNode, FieldResult, bool) {
	if tg.kind == targetRef {
		node, found := v.node(tg.value)
		fr := FieldResult{Ref: tg.value, Score: 1, Confidence: semantic.CalibrateConfidence(1), Source: sourceHint}
		if !found {
			fr.Score = 0
			fr.Confidence = semantic.CalibrateConfidence(0)
			fr.Reason = reasonRefNotFound
			return observe.A11yNode{}, fr, false
		}
		return node, fr, true
	}

	query := fallbackQuery
	if tg.kind == targetQuery {
		query = tg.value
	}
	res, err := opts.Matcher.Find(opts.ctx, query, v.descs, semantic.FindOptions{
		Threshold:       opts.Threshold,
		TopK:            len(v.descs),
		LexicalWeight:   opts.LexicalWeight,
		EmbeddingWeight: opts.EmbeddingWeight,
	})
	best, ok := pickBest(res.Matches)
	score := roundScore(best.Score)
	fr := FieldResult{Score: score, Confidence: semantic.CalibrateConfidence(score)}
	if err != nil || !ok {
		fr.Reason = reasonNoMatch
		return observe.A11yNode{}, fr, false
	}
	fr.Ref = best.Ref
	node, found := v.node(best.Ref)
	if !found {
		fr.Reason = reasonNoMatch
		return observe.A11yNode{}, fr, false
	}
	return node, fr, true
}

func pickBest(matches []semantic.ElementMatch) (semantic.ElementMatch, bool) {
	best, ok := semantic.ElementMatch{}, false
	var bestScore float64
	for _, m := range matches {
		s := roundScore(m.Score)
		switch {
		case !ok, s > bestScore, s == bestScore && refLess(m.Ref, best.Ref):
			best, bestScore, ok = m, s, true
		}
	}
	return best, ok
}

func roundScore(s float64) float64 {
	return math.Round(s*1e6) / 1e6
}

func fieldQuery(prop Property) string {
	query := prop.Name
	if split := strings.Join(words(prop.Name), " "); split != strings.ToLower(prop.Name) {
		query += " " + split
	}
	return strings.TrimSpace(query + " " + prop.Description)
}

func words(s string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, strings.ToLower(cur.String()))
			cur.Reset()
		}
	}
	prev := rune(0)
	for _, r := range s {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if unicode.IsUpper(r) && unicode.IsLower(prev) {
				flush()
			}
			cur.WriteRune(r)
		default:
			flush()
		}
		prev = r
	}
	flush()
	return out
}

func readValue(t Type, node observe.A11yNode) (any, string, bool) {
	if t == TypeBoolean {
		if node.Checked == observe.CheckedTrue || node.Checked == observe.CheckedFalse || node.Checked == observe.CheckedMixed {
			if b, ok := coerceBool(node, ""); ok {
				return b, sourceChecked, true
			}
			return nil, sourceChecked, false
		}
	}

	raw, source := rawValue(node)
	return coerce(t, node, raw, source)
}

func coerce(t Type, node observe.A11yNode, raw, source string) (any, string, bool) {
	if strings.TrimSpace(raw) == "" {
		return nil, "", false
	}
	switch t {
	case TypeString:
		return strings.TrimSpace(raw), source, true
	case TypeNumber:
		if f, ok := coerceNumber(raw); ok {
			return f, source, true
		}
		return nil, source, false
	case TypeInteger:
		if f, ok := coerceNumber(raw); ok {
			return int64(f), source, true
		}
		return nil, source, false
	case TypeBoolean:
		if b, ok := coerceBool(node, raw); ok {
			return b, source, true
		}
		return nil, source, false
	}
	return nil, source, false
}

func rawValue(node observe.A11yNode) (string, string) {
	switch {
	case strings.TrimSpace(node.Value) != "":
		return node.Value, sourceValue
	case strings.TrimSpace(node.Text) != "":
		return node.Text, sourceText
	case strings.TrimSpace(node.Name) != "":
		return node.Name, sourceName
	}
	return "", ""
}

func coercionReason(t Type) string {
	switch t {
	case TypeNumber, TypeInteger:
		return reasonNotNumeric
	case TypeBoolean:
		return reasonNotBoolean
	default:
		return reasonNoMatch
	}
}

func canonicalOrder(nodes []observe.A11yNode) []observe.A11yNode {
	ordered := make([]observe.A11yNode, len(nodes))
	copy(ordered, nodes)
	sort.SliceStable(ordered, func(i, j int) bool {
		return refLess(ordered[i].Ref, ordered[j].Ref)
	})
	return ordered
}

func refLess(a, b string) bool {
	na, oka := refNum(a)
	nb, okb := refNum(b)
	if oka && okb {
		return na < nb
	}
	if oka != okb {
		return oka
	}
	return a < b
}

func refNum(ref string) (int, bool) {
	if len(ref) < 2 || ref[0] != 'e' {
		return 0, false
	}
	n, err := strconv.Atoi(ref[1:])
	if err != nil {
		return 0, false
	}
	return n, true
}
