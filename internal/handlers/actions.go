package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pinchtab/pinchtab/internal/activity"
	"github.com/pinchtab/pinchtab/internal/api/types"
	"github.com/pinchtab/pinchtab/internal/bridge"
	bridgecdpops "github.com/pinchtab/pinchtab/internal/bridge/cdpops"
	"github.com/pinchtab/pinchtab/internal/browserops"
	"github.com/pinchtab/pinchtab/internal/browsers"
	"github.com/pinchtab/pinchtab/internal/config"
	"github.com/pinchtab/pinchtab/internal/httpx"
	"github.com/pinchtab/pinchtab/internal/remedy"
	"github.com/pinchtab/pinchtab/internal/routes"
	"github.com/pinchtab/pinchtab/internal/selector"
	"github.com/pinchtab/pinchtab/internal/session"
	"github.com/pinchtab/pinchtab/internal/textmatch"
	"github.com/pinchtab/semantic/recovery"
)

func resolveOwner(r *http.Request, fallback string) string {
	if o := strings.TrimSpace(r.Header.Get("X-Owner")); o != "" {
		return o
	}
	if o := strings.TrimSpace(r.URL.Query().Get("owner")); o != "" {
		return o
	}
	return strings.TrimSpace(fallback)
}

func (h *Handlers) enforceTabLease(tabID, owner string) error {
	if tabID == "" {
		return nil
	}
	lock := h.Bridge.TabLockInfo(tabID)
	if lock == nil {
		return nil
	}
	if owner == "" {
		return fmt.Errorf("tab %s is locked by %s; owner required", tabID, lock.Owner)
	}
	if owner != lock.Owner {
		return fmt.Errorf("tab %s is locked by %s", tabID, lock.Owner)
	}
	return nil
}

// rejectMixedBrowsers returns the first action's browser as the request browser,
// rejecting (with a 400) any later action that names a different browser, since a
// batch/macro executes on a single browser. noun/field tune the error wording
// ("batch"/"actions" vs "macro"/"steps").
func rejectMixedBrowsers(w http.ResponseWriter, actions []bridge.ActionRequest, noun, field string) (string, bool) {
	var requestBrowser string
	if len(actions) > 0 {
		requestBrowser = strings.TrimSpace(actions[0].Browser)
	}
	for i, a := range actions {
		if b := strings.TrimSpace(a.Browser); b != "" && !strings.EqualFold(b, requestBrowser) {
			httpx.Error(w, 400, fmt.Errorf("mixed browser values in a %s are not supported: %s[0]=%q, %s[%d]=%q", noun, field, requestBrowser, field, i, b))
			return "", false
		}
	}
	return requestBrowser, true
}

func rejectMultiStepSubmitClicks(w http.ResponseWriter, actions []bridge.ActionRequest, noun, field string) bool {
	for i, action := range actions {
		if bridge.IsSubmitClick(action.Kind, action) {
			httpx.ErrorCode(
				w,
				http.StatusBadRequest,
				"click_submit_requires_single_action",
				fmt.Sprintf("%s %s[%d] uses click submit; use a single /action request so its bounded post-state can be reported", noun, field, i),
				false,
				nil,
			)
			return false
		}
	}
	return true
}

// A stale ref whose target submits a form is refused, and the only correct next move is to
// re-read the page and click the ref that is actually there. `--submit` is the wrong advice
// from this state — it answers 404 from the same staleness — so the remedy is the snapshot.
const staleSubmitTargetHint = "The ref came from an older snapshot and now resolves to a control that submits a form. Nothing was dispatched. Take a fresh snapshot and click the ref it reports; do not retry this ref, and do not add --submit, which cannot resolve a stale ref either."

var reSnapshot = remedy.Declare("pinchtab snap")

func staleSubmitTargetDetails() map[string]any {
	details := remedy.Details(staleSubmitTargetHint, reSnapshot.Remedy())
	// The submit family reports dispatch state on every refusal, and this one is the
	// reason the card exists: nothing was clicked.
	details["dispatched"] = false
	return details
}

// The single route's HTTP error and a batch or macro step's entry are the same
// classification, so a stale submit target's doNotRetry reaches the agent from both.
type actionErrorReply struct {
	status    int
	code      string
	message   string
	retryable bool
	details   map[string]any
}

func (f actionErrorReply) write(w http.ResponseWriter) {
	httpx.ErrorCode(w, f.status, f.code, f.message, f.retryable, f.details)
}

func (h *Handlers) classifyActionError(err error, req bridge.ActionRequest, tabID string, rr *recovery.RecoveryResult, dispatchMayHaveLanded bool) actionErrorReply {
	prefixed := fmt.Sprintf("action %s: %v", req.Kind, err)
	var noOption *bridgecdpops.NoOptionMatchError
	var elementState *bridgecdpops.ElementStateError
	var unsafeRecovery *UnsafeRecoveryError
	switch {
	case errors.Is(err, bridge.ErrUnknownAction):
		return h.unknownActionKind(req.Kind)
	case errors.Is(err, bridge.ErrInvalidActionRequest):
		return actionErrorReply{status: http.StatusBadRequest, code: "invalid_action_request", message: prefixed}
	case errors.Is(err, bridge.ErrUnknownKey):
		return actionErrorReply{status: http.StatusBadRequest, code: "unknown_key", message: prefixed}
	case errors.Is(err, ErrStaleSubmitTarget):
		return actionErrorReply{status: http.StatusNotFound, code: "submit_target_not_found", message: refNotFound(req.Ref).Error(), details: staleSubmitTargetDetails()}
	case errors.As(err, &unsafeRecovery):
		return unsafeRecoveryFailure(unsafeRecovery)
	case browserops.IsIDPIBlocked(err):
		return actionErrorReply{status: http.StatusForbidden, code: "idpi_blocked", message: err.Error()}
	}
	if message, dialog, ok := h.mapDialogBlockingError(err, req.Kind, tabID); ok {
		return actionErrorReply{status: http.StatusConflict, code: dialogBlockedCode, message: message, details: dialogBlockedDetails(tabID, dialog, true)}
	}
	if errors.Is(err, bridgecdpops.ErrNodeDetached) {
		err = bridgecdpops.RefuseReplacedDocument(err)
		prefixed = fmt.Sprintf("action %s: %v", req.Kind, err)
	}
	switch {
	case errors.Is(err, ErrTargetNotFound):
		return refNotFoundFailure(err, rr)
	case selectorFailureCode(err) != "":
		return actionErrorReply{status: selectorFailureStatus(err), code: selectorFailureCode(err), message: err.Error(), details: selectorFailureDetails(err)}
	case errors.As(err, &noOption):
		return actionErrorReply{status: http.StatusUnprocessableEntity, code: "option_not_found", message: prefixed, details: map[string]any{
			"available": noOption.Available,
			"hint":      availableOptionsHint(noOption.Available),
		}}
	case errors.As(err, &elementState):
		return elementStateFailure(elementState, prefixed, req)
	}
	var details map[string]any
	if dispatchMayHaveLanded {
		details = map[string]any{
			"dispatch":   "unconfirmed",
			"doNotRetry": true,
		}
	}
	return actionErrorReply{status: http.StatusInternalServerError, code: "action_failed", message: prefixed, retryable: actionFailureIsRetryable(err, dispatchMayHaveLanded), details: details}
}

// Never retryable: an absent target stays absent. The matcher's diagnosis rides in
// details, not in the sentence a caller reads as the reason.
func refNotFoundFailure(err error, rr *recovery.RecoveryResult) actionErrorReply {
	details := map[string]any{"dispatched": false}
	if rr != nil {
		details["recovery"] = rr
	}
	return actionErrorReply{status: http.StatusNotFound, code: "ref_not_found", message: err.Error(), details: details}
}

func unsafeRecoveryFailure(err *UnsafeRecoveryError) actionErrorReply {
	hint := "The element this ref named is gone; the closest match has another name. Re-snapshot and pick the element you mean."
	if err.Ambiguous() {
		hint = "The element this ref named is gone and several elements shared its name, so the target is ambiguous. Re-snapshot and pick the element you mean."
	}
	details := remedy.Details(hint, reSnapshot.Remedy())
	details["dispatched"] = false
	details["originalRef"] = err.OriginalRef
	details["originalName"] = err.OriginalName
	if err.Ambiguous() {
		details["ambiguous"] = true
		details["originalNamesakes"] = err.OriginalNamesakes
	}
	details["candidateRef"] = err.CandidateRef
	details["candidateName"] = err.CandidateName
	return actionErrorReply{status: http.StatusConflict, code: string(bridgecdpops.ElementReplaced), message: err.Error(), details: details}
}

func availableOptionsHint(options []bridgecdpops.SelectOption) string {
	if len(options) == 0 {
		return "the <select> has no options"
	}
	rendered := make([]string, len(options))
	for i, o := range options {
		if o.Text == "" || o.Text == o.Value {
			rendered[i] = fmt.Sprintf("%q", o.Value)
			continue
		}
		rendered[i] = fmt.Sprintf("%q (%s)", o.Value, o.Text)
	}
	return "available options: " + strings.Join(rendered, ", ")
}

func elementStateFailure(err *bridgecdpops.ElementStateError, message string, req bridge.ActionRequest) actionErrorReply {
	details := map[string]any{}
	if err.Element != "" {
		details["element"] = err.Element
	}
	retryable := false
	switch err.State {
	case bridgecdpops.ElementNotEditable:
		retryable = true
		details["hint"] = "The element is disabled. Wait until the page enables it, then retry."
	case bridgecdpops.ElementNotVisible:
		retryable = true
		details["hint"] = fmt.Sprintf("The element is not rendered. Wait for it to appear (pinchtab wait %s), then retry.", waitTarget(req))
	case bridgecdpops.ElementNotSelect:
		details["hint"] = "custom dropdown: click the combobox, then click the option (or use fill for text inputs)"
	}
	if len(details) == 0 {
		details = nil
	}
	return actionErrorReply{status: http.StatusUnprocessableEntity, code: string(err.State), message: message, retryable: retryable, details: details}
}

func waitTarget(req bridge.ActionRequest) string {
	for _, requested := range []string{req.RequestedSelector, req.Selector, req.Ref} {
		if requested != "" {
			return strconv.Quote(requested)
		}
	}
	return "'<selector>'"
}

func actionFailureIsRetryable(err error, dispatchMayHaveLanded bool) bool {
	if err == nil || dispatchMayHaveLanded {
		return false
	}
	return !errors.Is(err, ErrTargetNotFound) && !errors.Is(err, bridge.ErrInvalidActionRequest)
}

func (h *Handlers) mapDialogBlockingError(err error, kind, tabID string) (string, *bridge.DialogState, bool) {
	var dialogErr *bridge.ErrDialogBlocking
	if errors.As(err, &dialogErr) {
		dialog := &bridge.DialogState{Type: dialogErr.DialogType, Message: dialogErr.DialogMessage}
		return dialogOpenedMessage(kind, dialog), dialog, true
	}
	if isTimeoutWithPendingDialog(err, tabID, h.Bridge) {
		dialog := pendingTabDialog(h.Bridge, tabID)
		return fmt.Sprintf("action %s timed out; a JavaScript dialog is blocking (%s: %q)", kind, dialog.Type, dialog.Message), dialog, true
	}
	return "", nil, false
}

func (h *Handlers) failedStep(index int, req bridge.ActionRequest, tabID string, err error, rr *recovery.RecoveryResult) actionResult {
	failure := h.classifyActionError(err, req, tabID, rr, false)
	if failure.code == dialogBlockedCode {
		failure.message = dialogBlockedStepError(failure.message)
	}
	return actionResult{Index: index, Success: false, Error: failure.message, Code: failure.code, Details: failure.details}
}

// runResolvedActionStep executes one already-resolved action (selector resolution,
// kind check, intent caching, and the refMissing/Recovery guard stay with the
// caller) and shapes the result. On success it follows an auto-switched tab,
// returning the possibly-updated ctx and tab id so the batch/macro loop carries
// them forward. The caller owns the tCtx lifetime.
func (h *Handlers) runResolvedActionStep(
	ctx, tCtx context.Context,
	r *http.Request,
	w http.ResponseWriter,
	step *bridge.ActionRequest,
	cfg *config.RuntimeConfig,
	tabID string,
	index int,
	refMissing bool,
) (actionResult, context.Context, string) {
	res, _, rr, err := h.executeActionResilient(tCtx, step, cfg, tabID, refMissing)
	nextCtx := ctx
	nextTabID := tabID
	if err == nil {
		if switched := switchedTabFromActionResult(res); switched != "" {
			switchedCtx, switchedTabID, switchErr := h.tabContext(r, switched)
			if switchErr != nil {
				err = fmt.Errorf("auto-switch tab %s: %w", switched, switchErr)
			} else {
				nextCtx = switchedCtx
				nextTabID = switchedTabID
				h.markCreatedTab(w, r, nextTabID)
				h.recordResolvedTab(r, nextTabID)
			}
		}
	}
	if err != nil {
		return h.failedStep(index, *step, nextTabID, err, rr), nextCtx, nextTabID
	}
	return actionResult{Index: index, Success: true, Result: res}, nextCtx, nextTabID
}

// queryUndecodedActionFields maps each bridge.ActionRequest JSON key the GET form does not
// decode to why. It is the OWNER of that fact: the GET branch refuses a request carrying one
// of these, and the query/body parity guard excuses exactly these from comparison. A shift
// click sent as ?modifiers=8 used to answer 200 for a plain click, so an undecoded field
// recorded here but not enforced is a wrong action reported as success.
var queryUndecodedActionFields = map[string]string{
	"hasText":   "derived: the flag comes from the presence of text/value, so it is not a parameter of its own",
	"hasToXY":   "derived: the flag comes from the presence of toX/toY",
	"mode":      "the GET form cannot express it; a caller needing it must POST",
	"frameW":    "the GET form cannot express it; a caller needing it must POST",
	"frameH":    "the GET form cannot express it; a caller needing it must POST",
	"modifiers": "the GET form cannot express it; a caller needing a key chord must POST",
	"dragX":     "the GET form cannot express it; a caller needing a drag must POST",
	"dragY":     "the GET form cannot express it; a caller needing a drag must POST",
	"toNodeId":  "the GET form cannot express it; a caller needing a drag destination by node must POST",
	"waitNav":   "the GET form cannot express it; a caller needing to wait for navigation must POST",
	"fast":      "the GET form cannot express it; a caller needing it must POST",
	"humanize":  "the GET form cannot express it; a caller needing humanized input must POST",
}

// unsupportedQueryFields names every recorded field the query supplies, sorted, so the
// refusal is the same message on every run rather than whichever key the map yielded first.
// Presence follows the decoder's own rule — a non-empty value — so ?humanize= is absent
// rather than an unsupported request.
func unsupportedQueryFields(q url.Values) []string {
	var offenders []string
	for key := range queryUndecodedActionFields {
		if strings.TrimSpace(q.Get(key)) != "" {
			offenders = append(offenders, key)
		}
	}
	sort.Strings(offenders)
	return offenders
}

// getOnlyActionQueryKeys are the parameters HandleAction reads from the query ITSELF, which
// bridge.ActionRequest therefore does not declare. They exist because the GET form has no JSON
// body to carry them, so deriving the allow-list from the request type alone refuses a
// parameter this handler implements — the refusal would name the key as "not a parameter of
// /action" while the code reading it sits in the same function.
//
// Each entry records why it is GET-only. TestEveryQueryParameterActionReadsIsAllowed is the
// guard that keeps this in step: it walks every r.URL.Query().Get literal in actions.go and
// requires the key to be allowed, so the next GET-only parameter cannot be silently refused.
var getOnlyActionQueryKeys = map[string]string{
	"timeout": "per-request action timeout in seconds; the GET form has no body to carry it, so HandleAction reads it from the query",
}

func parseActionTimeout(q url.Values, fallback time.Duration) (time.Duration, error) {
	d := newQueryDecoder(q)
	if !d.present("timeout") {
		return fallback, nil
	}
	var seconds float64
	d.Float("timeout", &seconds)
	if err := d.Err(); err != nil {
		return fallback, err
	}
	if !(seconds > 0 && seconds <= 60) {
		return fallback, fmt.Errorf("query parameter \"timeout\" must be a number of seconds in (0, 60] (got %v)", seconds)
	}
	return time.Duration(seconds * float64(time.Second)), nil
}

// actionQueryKeys is the complete set of meaningful /action query parameters, derived from its
// TWO owners rather than listed by hand: every field bridge.ActionRequest declares, plus what
// the handler reads from the query itself. A field added to either is accepted with no edit
// here, and anything else is a typo or a stray parameter the GET form would drop without a word.
var actionQueryKeys = actionRequestJSONKeys()

func actionRequestJSONKeys() map[string]struct{} {
	keys := jsonKeys(bridge.ActionRequest{})
	for key := range getOnlyActionQueryKeys {
		keys[key] = struct{}{}
	}
	return keys
}

func jsonKeys(values ...any) map[string]struct{} {
	keys := make(map[string]struct{})
	for _, v := range values {
		for _, field := range reflect.VisibleFields(reflect.TypeOf(v)) {
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if name != "" && name != "-" {
				keys[name] = struct{}{}
			}
		}
	}
	return keys
}

var (
	postActionBodyKeys  = jsonKeys(bridge.ActionRequest{})
	batchActionBodyKeys = jsonKeys(actionsRequest{}, bridge.ActionRequest{})
)

// batchActionQueryKeys is the accepted query-parameter set for the batch POST
// /actions endpoint: only the keys this route actually reads from the query. The
// batch takes its steps from the JSON body and its target tab from the
// body/path/current-tab rule — never from the query — so the one meaningful query
// key is owner, read by resolveOwner (the r.URL.Query().Get("owner") near the top
// of this file). Everything else would be silently dropped: a per-step action
// field, a mistargeted ?tab= or ?tabId= (the batch ignores a query tabId and would
// run on the current tab), any typo. Each is refused by postQueryFieldsError, as on
// POST /action. Pinned as a subset of actionQueryKeys by
// TestBatchActionQueryKeysAreActionParameters.
var batchActionQueryKeys = map[string]struct{}{
	"owner": {},
}

// postActionQueryKeys is the accepted query-parameter set for POST /action. The body
// is authoritative, so the handler reads nothing else from the query except owner
// (resolveOwner) and browser — MCP's routedPathWithBody appends ?browser= to every
// POST /action and the multi-instance router reads it to pick the instance, so
// refusing it would 400 a browser-targeted MCP action. Every other query key would be
// silently dropped — a mistargeted ?tab=/?tabId= running on the current tab, a typo —
// so it is refused by postQueryFieldsError, as on the batch route. Pinned as a subset of
// actionQueryKeys by TestPostActionQueryKeysAreActionParameters.
var postActionQueryKeys = map[string]struct{}{
	"owner":   {},
	"browser": {},
}

// unknownQueryFields names every supplied parameter not in the known set, sorted
// so the refusal reads the same on every run. Presence follows the decoder's own
// rule — a non-empty value — so ?_= is absent rather than an unknown request.
func unknownQueryFields(q url.Values, known map[string]struct{}) []string {
	var unknown []string
	for key := range q {
		if _, ok := known[key]; ok {
			continue
		}
		if strings.TrimSpace(q.Get(key)) == "" {
			continue
		}
		unknown = append(unknown, key)
	}
	sort.Strings(unknown)
	return unknown
}

func unknownQueryFieldsError(unknown []string) error {
	named := make([]string, 0, len(unknown))
	for _, key := range unknown {
		if near := nearestQueryKey(key, actionQueryKeys); near != "" {
			named = append(named, fmt.Sprintf("%s (did you mean %s?)", key, near))
			continue
		}
		named = append(named, key)
	}
	return fmt.Errorf("%s: not a parameter of /action and would be silently dropped; check the spelling or send the request as POST /action with a JSON body", strings.Join(named, ", "))
}

func postQueryFieldsError(route string, unknown []string, bodyKeys, queryKeys map[string]struct{}) error {
	candidates := make(map[string]struct{}, len(bodyKeys)+len(queryKeys))
	for key := range bodyKeys {
		candidates[key] = struct{}{}
	}
	for key := range queryKeys {
		candidates[key] = struct{}{}
	}
	named := make([]string, 0, len(unknown))
	for _, key := range unknown {
		if _, inBody := bodyKeys[key]; inBody {
			named = append(named, key+" belongs in the JSON body, not the query")
			continue
		}
		near := nearestQueryKey(key, candidates)
		_, nearInQuery := queryKeys[near]
		switch {
		case near == "":
			named = append(named, key+" is not a parameter of "+route)
		case nearInQuery:
			named = append(named, fmt.Sprintf("%s is not a parameter of %s (did you mean %s?)", key, route, near))
		default:
			named = append(named, fmt.Sprintf("%s is not a parameter of %s (did you mean %s? it belongs in the JSON body)", key, route, near))
		}
	}
	allowed := make([]string, 0, len(queryKeys))
	for key := range queryKeys {
		allowed = append(allowed, key)
	}
	sort.Strings(allowed)
	return fmt.Errorf("%s; %s reads only %s from the query and anything else would be silently dropped",
		strings.Join(named, "; "), route, strings.Join(allowed, ", "))
}

func nearestQueryKey(key string, candidates map[string]struct{}) string {
	lowerKey := strings.ToLower(key)
	if len(key) < 3 {
		return ""
	}
	best := ""
	bestDistance := 0
	for candidate := range candidates {
		lowerCandidate := strings.ToLower(candidate)
		if candidate == key || (len(key) < 4 && !strings.HasPrefix(lowerCandidate, lowerKey)) {
			continue
		}
		distance := textmatch.EditDistance(lowerKey, lowerCandidate)
		if best == "" || distance < bestDistance || (distance == bestDistance && candidate < best) {
			best, bestDistance = candidate, distance
		}
	}
	if bestDistance > 2 {
		return ""
	}
	return best
}

func decodeActionRequest(w http.ResponseWriter, r *http.Request) (bridge.ActionRequest, bool) {
	var req bridge.ActionRequest
	if r.Method == http.MethodGet {
		q := r.URL.Query()
		if offenders := unsupportedQueryFields(q); len(offenders) > 0 {
			httpx.Error(w, 400, fmt.Errorf("%s cannot be sent as query parameters and would be silently dropped; send this as POST /action with a JSON body", strings.Join(offenders, ", ")))
			return bridge.ActionRequest{}, false
		}
		if unknown := unknownQueryFields(q, actionQueryKeys); len(unknown) > 0 {
			httpx.Error(w, 400, unknownQueryFieldsError(unknown))
			return bridge.ActionRequest{}, false
		}
		d := newQueryDecoder(q)
		req.Kind = bridge.CanonicalActionKind(q.Get("kind"))
		req.TabID = q.Get("tabId")
		req.Owner = q.Get("owner")
		req.Ref = q.Get("ref")
		req.Selector = q.Get("selector")
		req.Text = q.Get("text")
		req.Value = q.Get("value")
		req.HasText = d.present("text") || d.present("value")
		req.Key = q.Get("key")
		req.DialogAction = strings.ToLower(strings.TrimSpace(q.Get("dialogAction")))
		req.DialogText = q.Get("dialogText")
		d.Int64("nodeId", &req.NodeID)
		if d.present("x") {
			d.Float("x", &req.X)
			req.HasXY = true
		}
		if d.present("y") {
			d.Float("y", &req.Y)
			req.HasXY = true
		}
		var hasXYParam bool
		d.Bool("hasXY", &hasXYParam)
		req.HasXY = req.HasXY || hasXYParam
		req.ToSelector = q.Get("toSelector")
		if d.present("toX") {
			d.Float("toX", &req.ToX)
			req.HasToXY = true
		}
		if d.present("toY") {
			d.Float("toY", &req.ToY)
			req.HasToXY = true
		}
		req.Button = q.Get("button")
		d.Bool("dismissBanners", &req.DismissBanners)
		d.Bool("dismissKnownInterstitials", &req.DismissKnownInterstitials)
		d.Bool("submit", &req.Submit)
		if d.present("autoSwitch") {
			var autoSwitch bool
			d.Bool("autoSwitch", &autoSwitch)
			req.AutoSwitch = &autoSwitch
		}
		if d.present("scrollX") {
			d.Int("scrollX", &req.ScrollX)
			req.HasScroll = true
		}
		if d.present("scrollY") {
			d.Int("scrollY", &req.ScrollY)
			req.HasScroll = true
		}
		var hasScrollParam bool
		d.Bool("hasScroll", &hasScrollParam)
		req.HasScroll = req.HasScroll || hasScrollParam
		req.ScrollTo = q.Get("scrollTo")
		if d.present("deltaX") {
			d.Int("deltaX", &req.DeltaX)
			req.HasDelta = true
		}
		if d.present("deltaY") {
			d.Int("deltaY", &req.DeltaY)
			req.HasDelta = true
		}
		var hasDeltaParam bool
		d.Bool("hasDelta", &hasDeltaParam)
		req.HasDelta = req.HasDelta || hasDeltaParam
		req.Browser = q.Get("browser")
		req.Vocab = q.Get("vocab")
		req.VocabTab = q.Get("vocabTab")
		if err := d.Err(); err != nil {
			httpx.Error(w, 400, err)
			return bridge.ActionRequest{}, false
		}
		return req, true
	}
	// POST takes its parameters from the JSON body, so a query parameter here is
	// silently dropped — a mistargeted ?tab=/?tabId= would run on the current tab, the
	// same wrong-tab-write hazard the batch route refuses. Refuse any stray key before
	// the action runs, with the owner/browser exceptions (browser is what MCP appends
	// and the multi-instance router reads).
	if unknown := unknownQueryFields(r.URL.Query(), postActionQueryKeys); len(unknown) > 0 {
		httpx.Error(w, 400, postQueryFieldsError("POST /action", unknown, postActionBodyKeys, postActionQueryKeys))
		return bridge.ActionRequest{}, false
	}
	req, ok := decodeJSONBody[bridge.ActionRequest](w, r)
	if !ok {
		return bridge.ActionRequest{}, false
	}
	req.Kind = bridge.CanonicalActionKind(req.Kind)
	req.DialogAction = strings.ToLower(strings.TrimSpace(req.DialogAction))
	return req, true
}

const vocabHeader = types.HeaderVocab

const vocabSupersededCode = "vocab_superseded"

func vocabTabMatches(vocabTab, resolvedTabID string) bool {
	return vocabTab == "" || vocabTab == resolvedTabID
}

func actionTargetsRef(req bridge.ActionRequest) bool {
	if req.NodeID != 0 {
		return false
	}
	if strings.TrimSpace(req.Ref) != "" {
		return true
	}
	return selector.Parse(req.Selector).Kind == selector.KindRef
}

func writeVocabSuperseded(w http.ResponseWriter, tabID string) {
	httpx.ErrorCode(w, http.StatusConflict, vocabSupersededCode,
		"ref vocabulary superseded: a newer snapshot renumbered this tab's refs, so a ref from the earlier snapshot no longer denotes the node it named — re-snapshot and use the refs from the latest response",
		true, map[string]any{"tabId": tabID})
}

func (h *Handlers) HandleAction(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeActionRequest(w, r)
	if !ok {
		return
	}

	routing, ok := h.resolveBrowserForRequest(w, r, req.TabID, strings.TrimSpace(req.Browser), browsers.RequestIntent{
		Shape:         browsers.ShapeInteraction,
		StateChanging: true,
	})
	if !ok {
		return
	}
	resolvedBrowser := routing.Browser
	effectiveCfg := routing.EffectiveCfg

	req.Browser = resolvedBrowser

	if req.Kind == "" {
		respondMissingParameter(w, missingParameter("kind"))
		return
	}
	if req.DialogAction != "" && req.DialogAction != "accept" && req.DialogAction != "dismiss" {
		httpx.Error(w, 400, fmt.Errorf("dialogAction must be 'accept' or 'dismiss'"))
		return
	}
	if err := bridge.ValidateSubmitAction(req.Kind, req); err != nil {
		httpx.ErrorCode(w, http.StatusBadRequest, "invalid_submit_action", err.Error(), false, nil)
		return
	}
	// Here rather than only inside the bridge action: the ghost-chrome proxy answers
	// fill from its static browser before the Chrome action runs, so a check living in
	// actionFill alone would be bypassed for one provider.
	if err := bridge.ValidateFillAction(req.Kind, req); err != nil {
		httpx.ErrorCode(w, http.StatusBadRequest, "missing_fill_text", err.Error(), false, nil)
		return
	}
	if err := bridge.ValidateButtonAction(req.Kind, req); err != nil {
		httpx.ErrorCode(w, http.StatusBadRequest, "invalid_mouse_button", err.Error(), false, nil)
		return
	}
	h.recordActionRequest(r, req)
	if !h.actionKindKnown(req.Kind) {
		h.unknownActionKind(req.Kind).write(w)
		return
	}

	var resolvedTabID string
	var ctx context.Context
	{
		var err error
		ctx, resolvedTabID, err = h.tabContext(r, req.TabID)
		if err != nil {
			WriteTabContextError(w, err, 404)
			return
		}
		if req.TabID == "" {
			req.TabID = resolvedTabID
		}
		owner := resolveOwner(r, req.Owner)
		if err := h.enforceTabLease(resolvedTabID, owner); err != nil {
			httpx.ErrorCode(w, 423, "tab_locked", err.Error(), false, nil)
			return
		}
		if _, ok := h.applyTabGuards(w, r, ctx, resolvedTabID, guardDialogBlocked|guardDomainPolicy|guardHandoffPause); !ok {
			return
		}
		defer h.armIdleLifecycle(resolvedTabID)
	}
	h.recordResolvedTab(r, resolvedTabID)
	w.Header().Set(activity.HeaderPTTabID, resolvedTabID)

	if req.Vocab == "" {
		req.Vocab = r.Header.Get(vocabHeader)
	}
	if req.Vocab != "" && actionTargetsRef(req) && vocabTabMatches(req.VocabTab, resolvedTabID) {
		if cache := h.Bridge.GetRefCache(resolvedTabID); cache != nil && cache.DomEpoch != "" && cache.DomEpoch != req.Vocab {
			writeVocabSuperseded(w, resolvedTabID)
			return
		}
	}

	vocabBefore := h.tabVocab(resolvedTabID)

	actionTimeout := effectiveCfg.ActionTimeout
	if r.Method == http.MethodGet {
		var timeoutErr error
		if actionTimeout, timeoutErr = parseActionTimeout(r.URL.Query(), actionTimeout); timeoutErr != nil {
			respondBadQuery(w, timeoutErr)
			return
		}
	}

	tCtx, tCancel := context.WithTimeout(ctx, actionTimeout)
	defer tCancel()
	go httpx.CancelOnClientDone(r.Context(), tCancel)

	if req.DismissKnownInterstitials {
		if _, err := h.dismissKnownInterstitials(tCtx, resolvedTabID); err != nil {
			httpx.ErrorCode(w, http.StatusConflict, "known_interstitial_not_dismissed", err.Error(), true, nil)
			return
		}
	}

	selectorResolution, err := h.resolveActionRequestSelector(tCtx, resolvedTabID, &req)
	if err != nil {
		h.respondResolutionFailure(w, selectorResolution.httpStatus(), err)
		return
	}
	destinationResolution, err := h.resolveActionRequestDestination(tCtx, resolvedTabID, &req)
	if err != nil {
		h.respondResolutionFailure(w, destinationResolution.httpStatus(), err)
		return
	}
	// Both ends of a drag come from one snapshot, so a stale destination gets the
	// same refresh-and-recover the source does instead of an unconditional 404;
	// only a destination that still cannot be found refuses, naming the
	// destination. A destination that resolved is intent-cached like the source,
	// so a later recovery refresh can descriptor-match it rather than trusting a
	// positional ref against a new snapshot.
	if destinationResolution.refMissing {
		h.refreshRefCache(tCtx, resolvedTabID)
		if err := h.refreshActionSecondaryTargets(tCtx, resolvedTabID, &req); err != nil {
			refNotFoundFailure(err, nil).write(w)
			return
		}
	} else if req.ToSelector != "" && req.ToNodeID != 0 && h.Recovery != nil {
		if toSel := selector.Parse(req.ToSelector); toSel.Kind == selector.KindRef {
			h.cacheActionIntent(resolvedTabID, bridge.ActionRequest{Ref: toSel.Value})
		}
	}
	refMissing := selectorResolution.refMissing
	submitClick := bridge.IsSubmitClick(req.Kind, req)
	if submitClick && refMissing {
		httpx.ErrorCode(w, http.StatusNotFound, "submit_target_not_found", refNotFound(req.Ref).Error(), false, staleSubmitTargetDetails())
		return
	}
	if submitClick && req.NodeID <= 0 {
		httpx.ErrorCode(w, http.StatusBadRequest, "invalid_submit_target", "click submit requires a selector, ref, or nodeId", false, map[string]any{
			"dispatched": false,
		})
		return
	}

	if req.Ref != "" && h.Recovery != nil && !refMissing {
		h.cacheActionIntent(resolvedTabID, req)
	}

	if refMissing && h.Recovery == nil {
		refNotFoundFailure(refNotFound(req.Ref), nil).write(w)
		return
	}

	var submitBefore submitStateSnapshot
	if submitClick {
		submitBefore, err = h.captureSubmitState(tCtx, resolvedTabID)
		if err != nil {
			httpx.ErrorCode(w, http.StatusInternalServerError, "submit_pre_state_failed", fmt.Sprintf("capture pre-submit state: %v", err), true, map[string]any{
				"dispatched": false,
			})
			return
		}
	}

	result, actionBackend, recoveryResult, actionErr := h.executeActionResilient(tCtx, &req, effectiveCfg, resolvedTabID, refMissing)
	h.publishVocabIfReepoched(w, resolvedTabID, vocabBefore)
	submitTimeoutWithDialog := submitClick && isTimeoutWithPendingDialog(actionErr, resolvedTabID, h.Bridge)
	actionTimedOut := errors.Is(actionErr, context.DeadlineExceeded)
	if submitClick && !submitTimeoutWithDialog && (actionErr == nil || actionTimedOut) {
		dispatch := "acknowledged"
		if actionTimedOut {
			dispatch = "unconfirmed"
		}

		// tCtx may be expired here. Keep the live tab context as the parent and
		// give post-state observation its own bounded, client-cancelable child.
		postCtx, postCancel := context.WithTimeout(ctx, postSubmitPollTimeout)
		go httpx.CancelOnClientDone(r.Context(), postCancel)
		postState, postErr := h.pollSubmitPostState(postCtx, resolvedTabID, submitBefore, dispatch, actionTimedOut)
		postCancel()
		if postErr != nil {
			httpx.ErrorCode(w, http.StatusInternalServerError, "submit_post_state_failed", postErr.Error(), false, map[string]any{
				"dispatch":       dispatch,
				"actionTimedOut": actionTimedOut,
				"doNotRetry":     true,
			})
			return
		}
		if result == nil {
			result = make(map[string]any)
		}
		result["postState"] = postState
		actionErr = nil
	}
	if actionErr != nil {
		failure := h.classifyActionError(actionErr, req, resolvedTabID, recoveryResult, submitClick)
		h.errorCodeWithCrashContext(w, failure.status, failure.code, failure.message, failure.retryable, failure.details)
		return
	}

	if actionBackend == "" {
		actionBackend = "chrome"
	}
	if actionBackend != "static" {
		h.maybeAutoSolve(tCtx, resolvedTabID, autoSolverTriggerAction)
		if req.WaitNav && req.DismissBanners {
			h.dismissBanners(tCtx, resolvedTabID, true)
		}
	}
	if switched := switchedTabFromActionResult(result); switched != "" {
		h.setCurrentTabForRequest(r, switched)
		h.markCreatedTab(w, r, switched)
		h.recordResolvedTab(r, switched)
	}
	actionRoute := routeMetadataFor(routing)
	h.recordActivity(r, activity.Update{Route: actionRoute})
	resp := map[string]any{"success": true, "result": result, "route": actionRoute}
	if recoveryResult != nil {
		resp["recovery"] = recoveryResult
	}
	if selectorResolution.resolved != nil {
		resp["resolved"] = selectorResolution.resolved
	}
	httpx.JSON(w, 200, resp)
}

// @Endpoint POST /tabs/{id}/action
func (h *Handlers) HandleTabAction(w http.ResponseWriter, r *http.Request) {
	h.withPathTabIDBody(w, r, h.HandleAction)
}

func (h *Handlers) actionKindKnown(kind string) bool {
	available := h.Bridge.AvailableActions()
	if len(available) == 0 {
		return true
	}
	for _, k := range available {
		if k == kind {
			return true
		}
	}
	return false
}

func (h *Handlers) unknownActionKind(kind string) actionErrorReply {
	message := fmt.Sprintf("%s: %s", bridge.ErrUnknownAction, kind)
	var details map[string]any
	if available := h.Bridge.AvailableActions(); len(available) > 0 {
		kinds := append([]string(nil), available...)
		sort.Strings(kinds)
		message += " - valid values: " + strings.Join(kinds, ", ")
		details = map[string]any{"validKinds": kinds}
	}
	return actionErrorReply{status: http.StatusBadRequest, code: "unknown_action_kind", message: message, details: details}
}

func (h *Handlers) HandleActions(w http.ResponseWriter, r *http.Request) {
	// Refuse a stray or mistargeted query parameter before any step runs, matching
	// the singular /action: the batch takes its steps and tab from the JSON body, so
	// a ?tab= (or any unknown key) would be silently dropped and the batch would run
	// on the current tab — a silent wrong-tab write.
	if unknown := unknownQueryFields(r.URL.Query(), batchActionQueryKeys); len(unknown) > 0 {
		httpx.Error(w, 400, postQueryFieldsError("POST /actions", unknown, batchActionBodyKeys, batchActionQueryKeys))
		return
	}

	req, ok := decodeJSONBody[actionsRequest](w, r)
	if !ok {
		return
	}

	if len(req.Actions) == 0 {
		httpx.Error(w, 400, fmt.Errorf("actions array is empty"))
		return
	}
	if !rejectMultiStepSubmitClicks(w, req.Actions, "batch", "actions") {
		return
	}

	h.handleActionsBatch(w, r, req)
}

// @Endpoint POST /tabs/{id}/actions
func (h *Handlers) HandleTabActions(w http.ResponseWriter, r *http.Request) {
	h.withPathTabIDBody(w, r, h.HandleActions)
}

func (h *Handlers) handleActionsBatch(w http.ResponseWriter, r *http.Request, req actionsRequest) {
	// Browser resolution: use the first action's browser field as the request
	// browser, then fall through session > instance > global default > chrome.
	requestBrowser, ok := rejectMixedBrowsers(w, req.Actions, "batch", "actions")
	if !ok {
		return
	}
	routing, ok := h.resolveBrowserForRequest(w, r, req.TabID, requestBrowser, browsers.RequestIntent{
		Shape:         browsers.ShapeInteraction,
		StateChanging: true,
	})
	if !ok {
		return
	}
	effectiveCfg := routing.EffectiveCfg

	var ctx context.Context
	var resolvedTabID string
	owner := resolveOwner(r, req.Owner)
	{
		var err error
		ctx, resolvedTabID, err = h.tabContext(r, req.TabID)
		if err != nil {
			WriteTabContextError(w, err, 404)
			return
		}
		if err := h.enforceTabLease(resolvedTabID, owner); err != nil {
			httpx.ErrorCode(w, 423, "tab_locked", err.Error(), false, nil)
			return
		}
	}
	if _, ok := h.applyTabGuards(w, r, ctx, resolvedTabID, guardDialogBlocked); !ok {
		return
	}

	run := newMultiStepRun(len(req.Actions), req.StopOnError)
	for i := 0; i < len(req.Actions) && !run.stopped; i++ {
		action := req.Actions[i]
		if action.TabID == "" {
			action.TabID = resolvedTabID
		} else if action.TabID != resolvedTabID {
			var err error
			ctx, resolvedTabID, err = h.tabContext(r, action.TabID)
			if err != nil {
				run.record(actionResult{Index: i, Success: false, Error: fmt.Sprintf("tab not found: %v", err)})
				continue
			}
			if err := h.enforceTabLease(resolvedTabID, owner); err != nil {
				run.record(actionResult{Index: i, Success: false, Error: err.Error()})
				continue
			}
		}
		run.enterTab(resolvedTabID, h.tabVocab(resolvedTabID))
		if _, ok := h.applyTabGuards(w, r, ctx, resolvedTabID, guardDomainPolicy); !ok {
			return
		}
		if dialog := pendingTabDialog(h.Bridge, resolvedTabID); dialog != nil {
			run.stop(dialogBlockedActionResult(i, resolvedTabID, dialog))
			continue
		}
		if err := h.enforceTabNotPausedForHandoff(resolvedTabID); err != nil {
			run.record(h.handoffPausedActionResult(i, resolvedTabID, err))
			continue
		}

		tCtx, tCancel := context.WithTimeout(ctx, effectiveCfg.ActionTimeout)
		var result actionResult
		result, ctx, resolvedTabID = h.runBatchStep(ctx, tCtx, r, w, &action, effectiveCfg, resolvedTabID, i)
		tCancel()
		run.record(result)
	}

	batchRoute := routeMetadataFor(routing)
	h.publishMultiStepVocab(w, run, resolvedTabID)
	h.writeMultiStepActionResult(w, r, ctx, resolvedTabID, run.results, len(req.Actions), batchRoute, nil)
}

func (h *Handlers) runBatchStep(
	ctx, tCtx context.Context,
	r *http.Request, w http.ResponseWriter,
	action *bridge.ActionRequest, cfg *config.RuntimeConfig,
	resolvedTabID string, index int,
) (actionResult, context.Context, string) {
	selectorResolution, resolveErr := h.resolveActionRequestSelector(tCtx, resolvedTabID, action)
	if resolveErr != nil {
		return h.failedStep(index, *action, resolvedTabID, resolveErr, nil), ctx, resolvedTabID
	}
	if action.Kind == "" {
		missing := missingParameter("kind")
		return actionResult{Index: index, Success: false, Error: missing.Error(), Code: CodeMissingParameter, Details: missing.details()}, ctx, resolvedTabID
	}
	result, ctx, resolvedTabID := h.runMultiStepActionTail(ctx, tCtx, r, w, action, cfg, resolvedTabID, index, selectorResolution.refMissing)
	result.Resolved = selectorResolution.resolved
	return result, ctx, resolvedTabID
}

type multiStepRun struct {
	results     []actionResult
	stopOnError bool
	stopped     bool
	vocabBefore map[string]string
}

func newMultiStepRun(steps int, stopOnError bool) *multiStepRun {
	return &multiStepRun{results: make([]actionResult, 0, steps), stopOnError: stopOnError, vocabBefore: map[string]string{}}
}

func (m *multiStepRun) enterTab(tabID, vocab string) {
	if _, seen := m.vocabBefore[tabID]; !seen {
		m.vocabBefore[tabID] = vocab
	}
}

func (h *Handlers) publishMultiStepVocab(w http.ResponseWriter, run *multiStepRun, tabID string) {
	if before, seen := run.vocabBefore[tabID]; seen {
		h.publishVocabIfReepoched(w, tabID, before)
	}
}

func (m *multiStepRun) record(result actionResult) {
	m.results = append(m.results, result)
	if !result.Success && m.stopOnError {
		m.stopped = true
	}
}

func (m *multiStepRun) stop(result actionResult) {
	m.results = append(m.results, result)
	m.stopped = true
}

func (h *Handlers) runMultiStepActionTail(
	ctx, tCtx context.Context,
	r *http.Request, w http.ResponseWriter,
	step *bridge.ActionRequest, cfg *config.RuntimeConfig,
	resolvedTabID string, index int, refMissing bool,
) (actionResult, context.Context, string) {
	if step.Ref != "" && h.Recovery != nil && !refMissing {
		h.cacheActionIntent(resolvedTabID, *step)
	}
	if refMissing && h.Recovery == nil {
		return actionResult{Index: index, Success: false, Error: refNotFound(step.Ref).Error()}, ctx, resolvedTabID
	}
	return h.runResolvedActionStep(ctx, tCtx, r, w, step, cfg, resolvedTabID, index, refMissing)
}

// writeMultiStepActionResult finalizes a multi-step run shared by the /actions
// batch and /macro surfaces: it counts successes, fires the auto-solver when any
// step succeeded, records the route activity, and writes the 200 JSON response.
// total is the requested step count (not len(results), which is shorter when
// StopOnError fired). extra carries surface-specific top-level keys (e.g. macro's
// "kind") merged into the shared {results,total,successful,failed,route} shape.
func (h *Handlers) writeMultiStepActionResult(
	w http.ResponseWriter, r *http.Request,
	ctx context.Context, resolvedTabID string,
	results []actionResult, total int,
	route *browserops.RouteMetadata, extra map[string]any,
) {
	successful := countSuccessful(results)
	failed := total - successful
	if successful > 0 {
		h.maybeAutoSolve(ctx, resolvedTabID, autoSolverTriggerAction)
	}
	h.recordActivity(r, activity.Update{
		Route: route,
		Steps: &activity.StepCounts{Total: total, Successful: successful, Failed: failed},
	})
	// The envelope answers 200 whatever happened inside it — that contract is
	// deliberate and the per-item results are correct — so the failure signal
	// travels on the channel built for it instead. Metrics, slog and the activity
	// record all read the recorded reason, and without this a run in which every
	// step failed is indistinguishable from one in which every step succeeded.
	if reason := multiStepFailureReason(results, total, successful); reason.message != "" {
		httpx.RecordFailureReason(w, reason.code, reason.message)
	}
	resp := map[string]any{
		"results":    results,
		"total":      total,
		"successful": successful,
		"failed":     failed,
		"route":      route,
	}
	for k, v := range extra {
		resp[k] = v
	}
	httpx.JSON(w, 200, resp)
}

type multiStepFailure struct {
	code    string
	message string
}

// multiStepFailureReason summarises a run for the recording channels: how many of
// how many steps failed, and the first failure's own code and message, which is
// the one a reader needs to act — the later ones are usually its consequence.
// A run with no failures records nothing, so a healthy batch stays at INFO and
// moves no counter.
func multiStepFailureReason(results []actionResult, total, successful int) multiStepFailure {
	failed := total - successful
	if failed <= 0 {
		return multiStepFailure{}
	}
	first := multiStepFailure{code: "multi_step_failed"}
	for _, result := range results {
		if result.Success {
			continue
		}
		if result.Code != "" {
			first.code = result.Code
		}
		first.message = result.Error
		break
	}
	summary := fmt.Sprintf("%d of %d steps failed", failed, total)
	if first.message != "" {
		summary += ": " + first.message
	}
	return multiStepFailure{code: first.code, message: summary}
}

func (h *Handlers) HandleMacro(w http.ResponseWriter, r *http.Request) {
	if !h.Config.AllowMacro {
		h.writeCapabilityDisabled(w, routes.CapMacro)
		return
	}
	req, ok := decodeJSONBody[struct {
		TabID       string                 `json:"tabId"`
		Owner       string                 `json:"owner"`
		Steps       []bridge.ActionRequest `json:"steps"`
		StopOnError bool                   `json:"stopOnError"`
		StepTimeout float64                `json:"stepTimeout"`
	}](w, r)
	if !ok {
		return
	}
	if len(req.Steps) == 0 {
		httpx.ErrorCode(w, 400, "bad_request", "steps array is empty", false, nil)
		return
	}
	if !rejectMultiStepSubmitClicks(w, req.Steps, "macro", "steps") {
		return
	}
	owner := resolveOwner(r, req.Owner)

	// Browser resolution: use the first step's browser field as the request
	// browser, then fall through session > instance > global default > chrome.
	macroRequestBrowser, ok := rejectMixedBrowsers(w, req.Steps, "macro", "steps")
	if !ok {
		return
	}
	var macroSessionBrowser string
	if sess, ok := session.FromRequest(r); ok && sess != nil {
		macroSessionBrowser = sess.Browser
	}
	var macroInstanceBrowser string
	if req.TabID != "" && h.Orchestrator != nil {
		if inst, ok := h.Orchestrator.FindInstanceByTab(req.TabID); ok && inst != nil && inst.Browser != "" {
			macroInstanceBrowser = inst.Browser
		}
	}
	macroResolvedBrowser := config.ResolveBrowser(macroRequestBrowser, macroSessionBrowser, macroInstanceBrowser, h.Config.DefaultBrowser, h.Config.BrowsersAvailable)
	if macroResolvedBrowser != config.BrowserChrome {
		if _, err := config.ParseBrowser(macroResolvedBrowser, h.Config.BrowsersAvailable); err != nil {
			httpx.Error(w, http.StatusBadRequest, err)
			return
		}
	}
	macroIntentBrowser := macroResolvedBrowser
	macroHandleDecision, err := checkBrowserCanHandle(macroResolvedBrowser, browsers.RequestIntent{
		Shape:         browsers.ShapeInteraction,
		StateChanging: true,
	})
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if macroHandleDecision.Decision == browsers.DecisionSkip {
		macroResolvedBrowser = config.BrowserChrome
	}

	macroEffectiveCfg, err := h.resolveEffectiveConfig(macroResolvedBrowser)
	if err != nil {
		var ambErr *config.AmbiguousBrowserError
		if errors.As(err, &ambErr) {
			httpx.ErrorCode(w, http.StatusBadRequest, "browser_ambiguous", err.Error(), false, map[string]any{
				"browser": ambErr.Browser,
				"targets": ambErr.Targets,
			})
		} else {
			httpx.Error(w, http.StatusBadRequest, err)
		}
		return
	}

	stepTimeout := macroEffectiveCfg.ActionTimeout
	if req.StepTimeout > 0 && req.StepTimeout <= 60 {
		stepTimeout = time.Duration(req.StepTimeout * float64(time.Second))
	}

	var ctx context.Context
	var resolvedTabID string
	{
		var err error
		ctx, resolvedTabID, err = h.tabContext(r, req.TabID)
		if err != nil {
			WriteTabContextError(w, err, 404)
			return
		}
		if err := h.enforceTabLease(resolvedTabID, owner); err != nil {
			httpx.ErrorCode(w, 423, "tab_locked", err.Error(), false, nil)
			return
		}
	}
	if _, ok := h.applyTabGuards(w, r, ctx, resolvedTabID, guardDialogBlocked); !ok {
		return
	}

	run := newMultiStepRun(len(req.Steps), req.StopOnError)
	for i := 0; i < len(req.Steps) && !run.stopped; i++ {
		step := req.Steps[i]
		if step.TabID == "" {
			step.TabID = resolvedTabID
		}
		run.enterTab(resolvedTabID, h.tabVocab(resolvedTabID))
		if _, ok := h.applyTabGuards(w, r, ctx, resolvedTabID, guardDomainPolicy); !ok {
			return
		}
		if dialog := pendingTabDialog(h.Bridge, resolvedTabID); dialog != nil {
			run.stop(dialogBlockedActionResult(i, resolvedTabID, dialog))
			continue
		}
		if err := h.enforceTabNotPausedForHandoff(resolvedTabID); err != nil {
			run.record(h.handoffPausedActionResult(i, resolvedTabID, err))
			continue
		}
		selectorCtx, selectorCancel := context.WithTimeout(ctx, stepTimeout)
		selectorResolution, resolveErr := h.resolveActionRequestSelector(selectorCtx, resolvedTabID, &step)
		selectorCancel()
		if resolveErr != nil {
			run.record(h.failedStep(i, step, resolvedTabID, resolveErr, nil))
			continue
		}

		tCtx, cancel := context.WithTimeout(ctx, stepTimeout)
		var result actionResult
		result, ctx, resolvedTabID = h.runMultiStepActionTail(ctx, tCtx, r, w, &step, macroEffectiveCfg, resolvedTabID, i, selectorResolution.refMissing)
		cancel()
		result.Resolved = selectorResolution.resolved
		run.record(result)
	}

	macroRoute := routeMetadataFor(browserRouting{
		Browser:        macroResolvedBrowser,
		IntentBrowser:  macroIntentBrowser,
		RequestBrowser: macroRequestBrowser,
		EffectiveCfg:   macroEffectiveCfg,
		Decision:       macroHandleDecision,
	})
	h.publishMultiStepVocab(w, run, resolvedTabID)
	h.writeMultiStepActionResult(w, r, ctx, resolvedTabID, run.results, len(req.Steps), macroRoute, map[string]any{"kind": "macro"})
}
