package bridge

import (
	"log/slog"
	"time"

	"github.com/chromedp/cdproto/target"
)

func (tm *TabManager) trackedCDPIDs() map[string]bool {
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	out := make(map[string]bool, len(tm.tabs))
	for _, entry := range tm.tabs {
		if entry != nil && entry.CDPID != "" {
			out[entry.CDPID] = true
		}
	}
	return out
}

func selectOrphanTargets(tracked map[string]bool, pages []*target.Info, limit int) []target.ID {
	orphans := make([]target.ID, 0)
	for i := len(pages) - 1; i >= 0; i-- {
		t := pages[i]
		if t == nil || t.Type != TargetTypePage {
			continue
		}
		if tracked[string(t.TargetID)] {
			continue
		}
		orphans = append(orphans, t.TargetID)
		if limit > 0 && len(orphans) >= limit {
			break
		}
	}
	return orphans
}

func (tm *TabManager) closeTarget(id target.ID) bool {
	if err := tm.closeCDPTarget(id); err != nil {
		slog.Debug("tab budget: orphan close failed", "targetId", id, "err", err)
		return false
	}
	return true
}

func (tm *TabManager) reconcileTabBudget() {
	if tm == nil || tm.config == nil || tm.config.MaxTabs <= 0 || tm.browserCtx == nil {
		return
	}

	pages, err := tm.ListTargets()
	if err != nil {
		slog.Debug("tab budget: launch reconcile skipped", "err", err)
		return
	}
	if len(pages) <= tm.config.MaxTabs {
		return
	}

	orphans := selectOrphanTargets(tm.trackedCDPIDs(), pages, len(pages)-tm.config.MaxTabs)
	closed := 0
	for _, id := range orphans {
		if !tm.closeTarget(id) {
			continue
		}
		closed++
	}
	if closed == 0 {
		return
	}

	deadline := time.Now().Add(5 * time.Second)
	live := len(pages)
	for {
		remaining, err := tm.ListTargets()
		if err != nil {
			break
		}
		live = len(remaining)
		if live <= tm.config.MaxTabs || time.Now().After(deadline) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	slog.Info("tab budget: reaped untracked targets on browser launch",
		"closed", closed, "live", live, "maxTabs", tm.config.MaxTabs)
}
