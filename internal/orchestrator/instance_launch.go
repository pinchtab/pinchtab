package orchestrator

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/config"
	"github.com/pinchtab/pinchtab/internal/profiles"
)

// logLaunchBinaryFailure records what the exec actually tried, unredacted. The error
// the caller gets back crosses the HTTP boundary, where the absolute path is rewritten
// to [path] — leaving "fork/exec [path]: exec format error", which names no file. The
// binary's size and mode go with it because the two failures an operator hits here, a
// truncated install and a foreign-architecture build, are told apart by exactly those:
// a 0-byte candidate is self-evident, a full-size one is not.
func logLaunchBinaryFailure(instanceID, profile, binary string, cause error) {
	attrs := []any{
		"id", instanceID,
		"profile", profile,
		"binary", binary,
		"err", cause,
	}
	if info, statErr := os.Stat(binary); statErr == nil {
		attrs = append(attrs, "sizeBytes", info.Size(), "mode", info.Mode().String())
	} else {
		attrs = append(attrs, "statErr", statErr)
	}
	slog.Error("instance launch failed to exec the launch binary", attrs...)
}

var profileOwnerCheck = bridge.ProfileOwner

func (o *Orchestrator) recordBlockedLaunch(inst *InstanceInternal) {
	o.mu.Lock()
	o.dropBlockedLaunchesLocked(inst.ProfileName)
	o.instances[inst.ID] = inst
	o.syncInstanceToManager(&inst.Instance)
	o.mu.Unlock()
	slog.Error("instance launch blocked: profile held by another process", "id", inst.ID, "profile", inst.ProfileName, "err", inst.Error)
}

func (o *Orchestrator) dropBlockedLaunchesLocked(profileName string) {
	for id, inst := range o.instances {
		if inst.launchBlocked && inst.ProfileName == profileName {
			delete(o.instances, id)
			o.removeInstanceFromManager(id)
		}
	}
}

func (o *Orchestrator) Launch(name, port string, headless bool, extensionPaths []string) (*bridge.Instance, error) {
	opts := LaunchOptions{
		ExtensionPaths: extensionPaths,
	}
	return o.LaunchWithTargetSelection(name, port, headless, "", nil, opts)
}

type InstanceAlreadyRunningError struct {
	Instance  bridge.Instance
	PortClash bool
}

func (e *InstanceAlreadyRunningError) Error() string {
	if e.PortClash {
		return fmt.Sprintf("port %s already in use by instance %s (profile %q)", e.Instance.Port, e.Instance.ID, e.Instance.ProfileName)
	}
	return fmt.Sprintf("profile %q already has an active instance %s (%s)", e.Instance.ProfileName, e.Instance.ID, e.Instance.Status)
}

func (e *InstanceAlreadyRunningError) Details() map[string]any {
	return map[string]any{
		"instanceId": e.Instance.ID,
		"profile":    e.Instance.ProfileName,
		"port":       e.Instance.Port,
		"url":        e.Instance.URL,
		"status":     e.Instance.Status,
		"hint":       fmt.Sprintf("reuse instance %s at %s, or stop it with DELETE /instances/%s", e.Instance.ID, e.Instance.URL, e.Instance.ID),
	}
}

type PortInUseError struct {
	Port    string
	PID     int
	Command string
}

func (e *PortInUseError) Error() string {
	if e.PID <= 0 {
		return fmt.Sprintf("instance port %s is already in use on this machine", e.Port)
	}
	process := fmt.Sprintf("pid %d", e.PID)
	if e.Command != "" {
		process = fmt.Sprintf("%s (%s)", process, e.Command)
	}
	owner := "the process"
	if strings.Contains(strings.ToLower(e.Command), "pinchtab") {
		owner = "the stale process"
	}
	return fmt.Sprintf("instance port %s is already in use by %s; stop %s and restart PinchTab, for example: kill %d", e.Port, process, owner, e.PID)
}

func (e *PortInUseError) Details() map[string]any {
	details := map[string]any{"port": e.Port, "hint": "pick another port, or stop the process holding it"}
	if e.PID > 0 {
		details["pid"] = e.PID
		details["command"] = e.Command
	}
	return details
}

func (o *Orchestrator) activeInstanceOnPortLocked(port string) (*InstanceInternal, bool) {
	for _, inst := range o.instances {
		if inst.Port == port && instanceIsActive(inst) {
			return inst, true
		}
	}
	return nil, false
}

func (o *Orchestrator) LaunchWithOptions(name, port string, headless bool, opts LaunchOptions) (*bridge.Instance, error) {
	// Validate profile name to prevent path traversal attacks
	if err := profiles.ValidateProfileName(name); err != nil {
		return nil, err
	}
	reservedPorts := make([]int, 0, 2)
	defer func() {
		for _, reserved := range reservedPorts {
			o.ports().ReleasePort(reserved)
		}
	}()

	o.mu.Lock()

	if port == "" || port == "0" {
		o.mu.Unlock()
		allocatedPort, err := o.ports().AllocatePort()
		if err != nil {
			return nil, fmt.Errorf("failed to allocate port: %w", err)
		}
		port = fmt.Sprintf("%d", allocatedPort)
		reservedPorts = append(reservedPorts, allocatedPort)
		o.mu.Lock()
	} else {
		portInt, err := parsePortNumber(port)
		if err != nil {
			o.mu.Unlock()
			return nil, err
		}
		port = strconv.Itoa(portInt)
		if holder, held := o.activeInstanceOnPortLocked(port); held {
			o.mu.Unlock()
			return nil, &InstanceAlreadyRunningError{Instance: holder.Instance, PortClash: true}
		}
		o.mu.Unlock()
		if err := o.ports().ReservePort(portInt); err != nil {
			return nil, fmt.Errorf("failed to reserve port %s: %w", port, err)
		}
		if portInt >= o.ports().start && portInt <= o.ports().end {
			reservedPorts = append(reservedPorts, portInt)
		}
		o.mu.Lock()
	}

	if holder, held := o.activeInstanceOnPortLocked(port); held {
		o.mu.Unlock()
		return nil, &InstanceAlreadyRunningError{Instance: holder.Instance, PortClash: true}
	}
	for _, inst := range o.instances {
		if inst.ProfileName == name && instanceIsActive(inst) {
			o.mu.Unlock()
			return nil, &InstanceAlreadyRunningError{Instance: inst.Instance}
		}
	}
	portInspection := o.runner.InspectPort(port)
	if !portInspection.Available {
		o.mu.Unlock()
		err := &PortInUseError{Port: port, PID: portInspection.PID, Command: strings.TrimSpace(portInspection.Command)}
		slog.Error("instance launch blocked by port conflict", "profile", name, "port", port, "pid", portInspection.PID, "command", portInspection.Command, "error", err.Error())
		return nil, err
	}

	profileID := o.idMgr.ProfileID(name)
	instanceID := o.idMgr.InstanceID(profileID, name)

	if inst, ok := o.instances[instanceID]; ok && inst.Status == "running" {
		o.mu.Unlock()
		return nil, &InstanceAlreadyRunningError{Instance: inst.Instance}
	}

	o.mu.Unlock()

	cdpPort, err := o.ports().AllocatePort()
	if err != nil {
		return nil, fmt.Errorf("failed to allocate browser debug port: %w", err)
	}
	reservedPorts = append(reservedPorts, cdpPort)

	profilePath := filepath.Join(o.baseDir, name)
	if o.profiles != nil {
		if resolvedPath, err := o.profiles.ProfilePath(name); err == nil {
			profilePath = resolvedPath
		}
	}
	if err := profileOwnerCheck(profilePath); err != nil {
		o.recordBlockedLaunch(&InstanceInternal{
			Instance: bridge.Instance{
				ID:          instanceID,
				ProfileID:   profileID,
				ProfileName: name,
				Port:        port,
				Status:      "error",
				Error:       err.Error(),
				StartTime:   time.Now(),
			},
			launchBlocked: true,
		})
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(profilePath, "Default"), 0755); err != nil {
		return nil, fmt.Errorf("create profile dir: %w", err)
	}
	instanceStateDir := filepath.Join(profilePath, ".pinchtab-state")
	if err := os.MkdirAll(instanceStateDir, 0700); err != nil {
		return nil, fmt.Errorf("create state dir: %w", err)
	}
	if err := os.Chmod(instanceStateDir, 0700); err != nil {
		return nil, fmt.Errorf("set state dir permissions: %w", err)
	}

	requestedPolicy := cloneSecurityPolicy(opts.SecurityPolicy)
	// One read of the published config for the whole launch: a save landing
	// mid-launch must not have the policy come from one value and the target
	// from the next.
	cfg := o.cfg()
	effectivePolicy := effectiveSecurityPolicy(cfg, requestedPolicy)

	effectiveCfg := cfg
	hasTargets := cfg != nil && len(cfg.Targets) > 0
	targetPromoted := false
	// A resolved target name is authoritative: re-deriving from the provider
	// picks the wrong target when several targets share one provider.
	if targetName := strings.TrimSpace(opts.TargetName); targetName != "" && hasTargets {
		resolved, err := config.ResolveExplicitBrowserTarget(cfg, targetName)
		if err == nil {
			effectiveCfg = resolved.Config
			targetPromoted = true
		} else {
			slog.Warn("launch: resolved target name no longer resolves; falling back to provider-derived config", "target", targetName, "err", err)
		}
	}
	if browser := strings.TrimSpace(opts.Browser); !targetPromoted && browser != "" && hasTargets {
		// Lenient: only promote a target when the provider maps to an unambiguous
		// winner (single match, or the configured default among several); an
		// ambiguous/zero match leaves the provider-derived config in place.
		if target, _ := config.MatchBrowserToTarget(cfg, browser); target != "" {
			if resolved, err := config.ResolveExplicitBrowserTarget(cfg, target); err == nil {
				effectiveCfg = resolved.Config
			}
		}
	}

	childConfigPath, err := o.writeChildConfig(effectiveCfg, port, cdpPort, profilePath, instanceStateDir, headless, opts.ExtensionPaths, effectivePolicy)
	if err != nil {
		return nil, fmt.Errorf("write child config: %w", err)
	}

	env := o.childEnv(port, childConfigPath)

	if opts.Browser != "" {
		var configured []string
		if cfg != nil {
			configured = cfg.BrowsersAvailable
		}
		if _, err := config.ParseBrowser(opts.Browser, configured); err != nil {
			return nil, fmt.Errorf("invalid browser %q: %w", opts.Browser, err)
		}
	}

	logBuf := newRingBuffer(256 * 1024)
	slog.Info("starting instance process", "id", instanceID, "profile", name, "port", port)

	cmd, err := o.runner.Run(context.Background(), o.binary, []string{"bridge"}, env, logBuf, logBuf)
	if err != nil {
		logLaunchBinaryFailure(instanceID, name, o.binary, err)
		return nil, fmt.Errorf("failed to start: %w", err)
	}

	browser := opts.Browser
	if browser == "" && cfg != nil {
		browser = config.NormalizeBrowser(cfg.DefaultBrowser)
	}

	inst := &InstanceInternal{
		Instance: bridge.Instance{
			ID:             instanceID,
			ProfileID:      profileID,
			ProfileName:    name,
			Port:           port,
			URL:            o.childInstanceBaseURL(port),
			Mode:           bridge.ModeFromHeadless(headless),
			Headless:       headless,
			Status:         "starting",
			StartTime:      time.Now(),
			SecurityPolicy: effectivePolicy,
			Browser:        browser,
		},
		URL:     o.childInstanceBaseURL(port),
		cdpPort: cdpPort,
		cmd:     cmd,
		logBuf:  logBuf,

		requestedSecurityPolicy: requestedPolicy,
		requestedProvider:       opts.RequestedProvider,
		browser:                 opts.Browser,
		effectiveBinary:         effectiveBinaryFromCfg(effectiveCfg),
	}

	// Snapshot under the same lock that guards the monitor's writes, and before
	// the monitor exists. monitor -> applyStartupOutcome writes Status, URL and
	// Error on this very struct; returning &inst.Instance handed the caller a
	// live pointer into it, and POST /instances/start serializes that pointer to
	// the response with no lock held. The race detector reports it as
	// applyStartupOutcome (health.go) against bridge.Instance.MarshalJSON.
	//
	// snapshotWithFallbackMetadata already returns a detached copy for the
	// fallback path; this makes the plain path agree.
	o.mu.Lock()
	o.dropBlockedLaunchesLocked(name)
	o.instances[instanceID] = inst
	snapshot := inst.Instance
	o.mu.Unlock()
	reservedPorts = nil

	o.startMonitor(inst)

	return &snapshot, nil
}
