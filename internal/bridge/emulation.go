package bridge

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

func (b *Bridge) SetViewport(ctx context.Context, params ViewportParams) error {
	return chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		return emulation.SetDeviceMetricsOverride(params.Width, params.Height, params.DeviceScaleFactor, params.Mobile).
			WithScreenWidth(params.Width).
			WithScreenHeight(params.Height).
			Do(ctx)
	}))
}

func (b *Bridge) SetGeolocation(ctx context.Context, lat, lng, accuracy float64) error {
	return chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		return emulation.SetGeolocationOverride().
			WithLatitude(lat).
			WithLongitude(lng).
			WithAccuracy(accuracy).
			Do(ctx)
	}))
}

func (b *Bridge) SetEmulatedMedia(ctx context.Context, feature, value string) error {
	return chromedp.Run(ctx, applyMediaFeature(feature, value))
}

var mediaFeatureValues = map[string][]string{
	"prefers-color-scheme":         {"light", "dark", "no-preference"},
	"prefers-reduced-motion":       {"reduce", "no-preference"},
	"prefers-reduced-data":         {"reduce", "no-preference"},
	"prefers-reduced-transparency": {"reduce", "no-preference"},
	"prefers-contrast":             {"more", "less", "custom", "no-preference"},
	"forced-colors":                {"active", "none"},
	"color-gamut":                  {"srgb", "p3", "rec2020"},
}

// ValidateMediaFeature accepts a supported feature with one of its values, or
// an empty value, which clears that feature.
func ValidateMediaFeature(feature, value string) error {
	allowed, known := mediaFeatureValues[feature]
	if !known {
		features := slices.Sorted(maps.Keys(mediaFeatureValues))
		return fmt.Errorf("unknown media feature %q (value %q); supported: %s", feature, value, strings.Join(features, ", "))
	}
	if value != "" && !slices.Contains(allowed, value) {
		return fmt.Errorf("media feature %q does not accept value %q; allowed: %s", feature, value, strings.Join(allowed, ", "))
	}
	return nil
}

// CDP treats the feature list it is sent as the complete emulated set, so every
// write sends the tab's accumulated features rather than the one being changed.
var emulatedMedia = struct {
	sync.Mutex
	byTarget map[target.ID]map[string]string
}{byTarget: map[target.ID]map[string]string{}}

func applyMediaFeature(feature, value string) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		var tab target.ID
		if c := chromedp.FromContext(ctx); c != nil && c.Target != nil {
			tab = c.Target.TargetID
		}
		emulatedMedia.Lock()
		defer emulatedMedia.Unlock()
		features := maps.Clone(emulatedMedia.byTarget[tab])
		if features == nil {
			features = map[string]string{}
		}
		if value == "" {
			delete(features, feature)
		} else {
			features[feature] = value
		}
		list := make([]*emulation.MediaFeature, 0, len(features))
		for _, name := range slices.Sorted(maps.Keys(features)) {
			list = append(list, &emulation.MediaFeature{Name: name, Value: features[name]})
		}
		if err := emulation.SetEmulatedMedia().WithFeatures(list).Do(ctx); err != nil {
			return err
		}
		emulatedMedia.byTarget[tab] = features
		return nil
	}
}
