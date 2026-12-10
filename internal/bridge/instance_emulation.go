package bridge

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"
)

// InstanceEmulation is emulation requested without naming a tab. It applies to
// the tab in the request's context and to every tab the instance opens after
// it, the way a Playwright BrowserContext's viewport, colorScheme, geolocation,
// offline and extraHTTPHeaders options apply to each page the context creates.
//
// CDP emulation lives on one target. Before this, `set viewport` sent before
// the first navigate landed on the launch tab, the navigate opened a new tab,
// and every capture afterwards came out at the window size with exit 0.
//
// A nil field (an empty map for Media) leaves that setting as it was.
type InstanceEmulation struct {
	Viewport    *ViewportParams
	Geolocation *Geolocation
	Media       map[string]string
	Network     *NetworkConditions
	Headers     map[string]string
}

type Geolocation struct {
	Latitude  float64
	Longitude float64
	Accuracy  float64
}

func (e InstanceEmulation) merge(change InstanceEmulation) InstanceEmulation {
	out := e
	if change.Viewport != nil {
		v := *change.Viewport
		out.Viewport = &v
	}
	if change.Geolocation != nil {
		g := *change.Geolocation
		out.Geolocation = &g
	}
	if change.Network != nil {
		n := *change.Network
		out.Network = &n
	}
	if change.Headers != nil {
		out.Headers = maps.Clone(change.Headers)
	}
	if len(change.Media) > 0 {
		out.Media = maps.Clone(e.Media)
		if out.Media == nil {
			out.Media = make(map[string]string, len(change.Media))
		}
		maps.Copy(out.Media, change.Media)
	}
	return out
}

// SetInstanceEmulation applies change to the tab in ctx and keeps it for every
// tab opened later. Media features accumulate: CDP's setEmulatedMedia replaces
// the whole feature list, so the tab receives every feature set so far, not
// only the one in change.
func (b *Bridge) SetInstanceEmulation(ctx context.Context, change InstanceEmulation) error {
	b.instanceEmulationMu.Lock()
	merged := b.instanceEmulation.merge(change)
	b.instanceEmulationMu.Unlock()

	if err := b.applyEmulation(ctx, merged, change); err != nil {
		return err
	}

	b.instanceEmulationMu.Lock()
	b.instanceEmulation = b.instanceEmulation.merge(change)
	b.instanceEmulationMu.Unlock()
	return nil
}

func (b *Bridge) currentInstanceEmulation() InstanceEmulation {
	b.instanceEmulationMu.Lock()
	defer b.instanceEmulationMu.Unlock()
	return b.instanceEmulation
}

// applyInstanceEmulation replays the instance's emulation onto a new tab.
func (b *Bridge) applyInstanceEmulation(ctx context.Context) error {
	e := b.currentInstanceEmulation()
	return b.applyEmulation(ctx, e, e)
}

// applyEmulation applies the settings of e that fields names (non-nil, or a
// non-empty Media map) to the tab in ctx.
func (b *Bridge) applyEmulation(ctx context.Context, e, fields InstanceEmulation) error {
	if fields.Viewport != nil {
		if err := b.SetViewport(ctx, *e.Viewport); err != nil {
			return fmt.Errorf("viewport: %w", err)
		}
	}
	if fields.Geolocation != nil {
		g := e.Geolocation
		if err := b.SetGeolocation(ctx, g.Latitude, g.Longitude, g.Accuracy); err != nil {
			return fmt.Errorf("geolocation: %w", err)
		}
	}
	if len(fields.Media) > 0 {
		if err := b.setMediaFeatures(ctx, e.Media); err != nil {
			return fmt.Errorf("media: %w", err)
		}
	}
	if fields.Network != nil {
		if err := b.SetNetworkConditions(ctx, *e.Network); err != nil {
			return fmt.Errorf("network conditions: %w", err)
		}
	}
	if fields.Headers != nil {
		if err := b.SetExtraHTTPHeaders(ctx, e.Headers); err != nil {
			return fmt.Errorf("extra headers: %w", err)
		}
	}
	return nil
}

// mediaFeatures is the full feature list for one setEmulatedMedia call: the
// requested features plus prefers-reduced-motion=reduce when the instance runs
// with animations off and the caller did not set that feature itself. Without
// it, setting prefers-color-scheme on a no-animations instance silently turned
// reduced motion back off for that tab.
func (b *Bridge) mediaFeatures(features map[string]string) []*emulation.MediaFeature {
	all := maps.Clone(features)
	if all == nil {
		all = map[string]string{}
	}
	if _, set := all["prefers-reduced-motion"]; !set && b.Config != nil && b.Config.NoAnimations {
		all["prefers-reduced-motion"] = "reduce"
	}
	out := make([]*emulation.MediaFeature, 0, len(all))
	for _, name := range slices.Sorted(maps.Keys(all)) {
		out = append(out, &emulation.MediaFeature{Name: name, Value: all[name]})
	}
	return out
}

func (b *Bridge) setMediaFeatures(ctx context.Context, features map[string]string) error {
	list := b.mediaFeatures(features)
	return chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		return emulation.SetEmulatedMedia().WithFeatures(list).Do(ctx)
	}))
}
