package handlers

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	coreautosolver "github.com/pinchtab/pinchtab/internal/autosolver"
	"github.com/pinchtab/pinchtab/internal/autosolver/adapters"
	"github.com/pinchtab/pinchtab/internal/autosolver/catalog"
	autosolverllm "github.com/pinchtab/pinchtab/internal/autosolver/llm"
	autosolversemantic "github.com/pinchtab/pinchtab/internal/autosolver/semantic"
)

const (
	autoSolverTriggerNavigate = "navigate"
	autoSolverTriggerAction   = "action"

	// autoTriggerMaxAttempts caps retries on nav/action auto-triggers so a
	// missed challenge doesn't block the request path. Explicit POST /solve
	// still uses the fully configured MaxAttempts.
	autoTriggerMaxAttempts = 2

	// autoDetectHTMLTimeout bounds the detection HTML fetch on every nav/action
	// so a stuck CDP call is cancelled rather than leaking a worker.
	autoDetectHTMLTimeout = 5 * time.Second

	// autoTriggerRunBudget caps the total time an auto-trigger run can take
	// end-to-end (detection + retries). Safety valve for slow pages or solvers.
	autoTriggerRunBudget = 45 * time.Second
)

// maybeAutoSolve kicks off the autosolver pipeline for tabID in the background.
// It never blocks the caller: the HTTP request that triggered this returns
// immediately while the solver runs with its own bounded context. If the
// solver detects a challenge and fails, the tab is flipped to paused_handoff
// so subsequent action requests see the 409 handoff error.
func (h *Handlers) maybeAutoSolve(_ context.Context, tabID, trigger string) {
	if tabID == "" || h.autoSolverRunner == nil || !h.shouldAutoSolve(trigger) {
		return
	}

	go func() {
		runCtx, cancel := context.WithTimeout(context.Background(), autoTriggerRunBudget)
		defer cancel()

		if err := h.autoSolverRunner(runCtx, tabID); err != nil &&
			!errors.Is(err, context.Canceled) &&
			!errors.Is(err, context.DeadlineExceeded) {
			slog.Warn("autosolver auto-trigger failed",
				"trigger", trigger,
				"tab_id", tabID,
				"error", err)
		}
	}()
}

func (h *Handlers) shouldAutoSolve(trigger string) bool {
	if h == nil || h.Config == nil {
		return false
	}

	cfg := h.Config.AutoSolver
	if !cfg.Enabled || !cfg.AutoTrigger {
		return false
	}

	switch trigger {
	case autoSolverTriggerNavigate:
		return cfg.TriggerOnNavigate
	case autoSolverTriggerAction:
		return cfg.TriggerOnAction
	default:
		return false
	}
}

type autoSolveFunc func(ctx context.Context, page coreautosolver.Page, executor coreautosolver.ActionExecutor) (*coreautosolver.Result, error)

func (h *Handlers) runAutoSolver(ctx context.Context, tabID string) error {
	if h == nil || h.Config == nil || h.Bridge == nil {
		return nil
	}

	page, executor, err := adapters.NewFromBridge(h.Bridge, tabID)
	if err != nil {
		return err
	}
	return h.autoSolvePage(ctx, tabID, page, executor, h.autoTriggerSolve)
}

func (h *Handlers) autoTriggerSolve(ctx context.Context, page coreautosolver.Page, executor coreautosolver.ActionExecutor) (*coreautosolver.Result, error) {
	cfg := h.normalizedAutoSolverConfig()
	if cfg.MaxAttempts > autoTriggerMaxAttempts {
		cfg.MaxAttempts = autoTriggerMaxAttempts
	}
	as := h.buildAutoSolver(cfg, true)

	solveCtx, cancel := context.WithTimeout(ctx, estimateAutoSolverRunTimeout(cfg))
	defer cancel()
	return as.Solve(solveCtx, page, executor)
}

// autoSolvePage detects once, with a bounded HTML fetch, and keeps that intent
// for the handoff: the reason must name the challenge that fired, not whatever
// the page has become after the solve attempts.
func (h *Handlers) autoSolvePage(ctx context.Context, tabID string, page coreautosolver.Page, executor coreautosolver.ActionExecutor, solve autoSolveFunc) error {
	html, err := page.HTMLWithin(autoDetectHTMLTimeout)
	if err != nil {
		return err
	}

	intent := coreautosolver.DetectChallengeIntent(page.Title(), page.URL(), html)
	if intent == nil {
		return nil
	}

	result, err := solve(ctx, page, executor)
	if err != nil {
		return err
	}

	if result != nil {
		if result.Solved && result.Attempts > 0 {
			slog.Info("autosolver auto-trigger solved challenge",
				"tab_id", tabID,
				"solver", result.SolverUsed,
				"attempts", result.Attempts)
		} else if !result.Solved && result.Attempts > 0 {
			slog.Warn("autosolver auto-trigger did not solve challenge",
				"tab_id", tabID,
				"attempts", result.Attempts,
				"error", result.Error)
			h.autoHandoffAfterFailure(tabID, detectedChallengeType(intent))
		}
	}

	return nil
}

func detectedChallengeType(intent *coreautosolver.Intent) string {
	if intent.ChallengeType != "" {
		return intent.ChallengeType
	}
	return string(intent.Type)
}

// autoHandoffAfterFailure flips the tab into paused_handoff so action routes
// block and the dashboard/agent can escalate to a human. No-op if the tab is
// already paused or the bridge does not support handoff state.
func (h *Handlers) autoHandoffAfterFailure(tabID, challengeType string) {
	if tabID == "" {
		return
	}
	ctrl, ok := h.handoffController()
	if !ok {
		return
	}
	if state, exists := ctrl.TabHandoffState(tabID); exists && state.Status == "paused_handoff" {
		return
	}
	reason := "autosolver_unsolved"
	if trimmed := strings.TrimSpace(challengeType); trimmed != "" {
		reason = "autosolver_unsolved:" + trimmed
	}
	if _, err := h.pauseTabForHandoff(tabID, reason, "autosolver", 0); err != nil {
		slog.Warn("autosolver: auto-handoff failed",
			"tab_id", tabID,
			"reason", reason,
			"error", err)
	}
}

func (h *Handlers) normalizedAutoSolverConfig() coreautosolver.Config {
	cfg := coreautosolver.DefaultConfig()
	if h == nil || h.Config == nil {
		return cfg
	}

	cfg.Enabled = h.Config.AutoSolver.Enabled
	if h.Config.AutoSolver.MaxAttempts > 0 {
		cfg.MaxAttempts = h.Config.AutoSolver.MaxAttempts
	}
	if h.Config.AutoSolver.SolverTimeoutSec > 0 {
		cfg.SolverTimeout = time.Duration(h.Config.AutoSolver.SolverTimeoutSec) * time.Second
	}
	if h.Config.AutoSolver.RetryBaseDelayMs >= 0 {
		cfg.RetryBaseDelay = time.Duration(h.Config.AutoSolver.RetryBaseDelayMs) * time.Millisecond
	}
	if h.Config.AutoSolver.RetryMaxDelayMs >= 0 {
		cfg.RetryMaxDelay = time.Duration(h.Config.AutoSolver.RetryMaxDelayMs) * time.Millisecond
	}
	if len(h.Config.AutoSolver.Solvers) > 0 {
		configured := make([]string, 0, len(h.Config.AutoSolver.Solvers))
		for _, name := range h.Config.AutoSolver.Solvers {
			trimmed := strings.TrimSpace(name)
			if trimmed != "" {
				configured = append(configured, trimmed)
			}
		}
		if len(configured) > 0 {
			cfg.Solvers = configured
		}
	}
	cfg.LLMFallback = h.Config.AutoSolver.LLMFallback
	creds := h.Config.AutoSolver.Credentials
	cfg.Credentials = coreautosolver.Credentials{
		Login: coreautosolver.LoginCredentials{
			User:     creds.Login.User,
			Password: creds.Login.Password,
		},
		Signup: coreautosolver.SignupCredentials{
			Name:     creds.Signup.Name,
			Email:    creds.Signup.Email,
			Password: creds.Signup.Password,
		},
		Form: coreautosolver.FormCredentials{
			Field1: creds.Form.Field1,
			Field2: creds.Form.Field2,
			Email:  creds.Form.Email,
		},
	}

	cfg.APIKeys = h.autoSolverAPIKeys()

	return cfg
}

// autoSolverAPIKeys pairs each key-gated solver's name with the runtime field that
// carries its key. It is DATA, not the availability rule: which names are gated, and
// what a blank key means, are answered by internal/autosolver and the catalog. The
// pairing has to live here because internal/config cannot be imported from either —
// config imports the catalog, so the arrow only runs this way.
func (h *Handlers) autoSolverAPIKeys() map[string]string {
	if h == nil || h.Config == nil {
		return nil
	}
	return map[string]string{
		coreautosolver.CapsolverSolverName:  h.Config.AutoSolver.CapsolverKey,
		coreautosolver.TwoCaptchaSolverName: h.Config.AutoSolver.TwoCaptchaKey,
	}
}

// llmProviderForAutoSolver returns the configured LLM provider, or nil when no
// provider is configured. The provider is a skeleton today (returns
// "not yet implemented"); wiring it gated on LLMProvider makes the llmFallback
// switch live so it lights up automatically once a real client is implemented.
func (h *Handlers) llmProviderForAutoSolver() coreautosolver.LLMProvider {
	if h == nil || h.Config == nil {
		return nil
	}
	provider := strings.TrimSpace(h.Config.AutoSolver.LLMProvider)
	if provider == "" {
		return nil
	}
	return autosolverllm.NewProvider(autosolverllm.ProviderConfig{Provider: provider})
}

func (h *Handlers) buildAutoSolver(cfg coreautosolver.Config, includeSemantic bool) *coreautosolver.AutoSolver {
	var semanticEngine coreautosolver.SemanticEngine
	if includeSemantic {
		semanticEngine = autosolversemantic.NewAdapter(h.Matcher)
	}

	as := coreautosolver.New(cfg, semanticEngine, h.llmProviderForAutoSolver())
	for _, solver := range catalog.Registrable(cfg) {
		as.Registry().MustRegister(solver)
	}

	return as
}

func (h *Handlers) availableAutoSolverNames() []string {
	cfg := h.normalizedAutoSolverConfig()
	runnable := catalog.Available(cfg)
	available := make(map[string]bool, len(runnable))
	for _, name := range runnable {
		available[name] = true
	}

	names := make([]string, 0, len(available))
	seen := make(map[string]struct{}, len(available))
	for _, configured := range cfg.Solvers {
		if !available[configured] {
			continue
		}
		if _, ok := seen[configured]; ok {
			continue
		}
		names = append(names, configured)
		seen[configured] = struct{}{}
	}

	for _, fallback := range runnable {
		if !available[fallback] {
			continue
		}
		if _, ok := seen[fallback]; ok {
			continue
		}
		names = append(names, fallback)
		seen[fallback] = struct{}{}
	}

	return names
}

func (h *Handlers) isAvailableAutoSolver(name string) bool {
	for _, n := range h.availableAutoSolverNames() {
		if n == name {
			return true
		}
	}
	return false
}

func estimateAutoSolverRunTimeout(cfg coreautosolver.Config) time.Duration {
	attempts := cfg.MaxAttempts
	if attempts < 1 {
		attempts = 1
	}

	timeout := time.Duration(attempts) * cfg.SolverTimeout
	if attempts > 1 {
		timeout += time.Duration(attempts-1) * cfg.RetryMaxDelay
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return timeout + 2*time.Second
}
