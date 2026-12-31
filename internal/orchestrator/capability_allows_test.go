package orchestrator

import (
	"reflect"
	"strings"
	"testing"

	"github.com/pinchtab/pinchtab/internal/config"
	"github.com/pinchtab/pinchtab/internal/routes"
)

func TestAllowsAnswersEveryCatalogueCapabilityFromItsSetting(t *testing.T) {
	everyAllow := &config.RuntimeConfig{}
	v := reflect.ValueOf(everyAllow).Elem()
	for i := 0; i < v.NumField(); i++ {
		field := v.Type().Field(i)
		if strings.HasPrefix(field.Name, "Allow") && field.Type.Kind() == reflect.Bool {
			v.Field(i).SetBool(true)
		}
	}

	caps := routes.Capabilities()
	if len(caps) == 0 {
		t.Fatal("the route catalogue lists no capabilities; this census would pass vacuously")
	}
	o := orchWithConfig(nil)
	for _, capability := range caps {
		o.ApplyRuntimeConfig(everyAllow)
		if !o.Allows(capability) {
			t.Errorf("Allows(%q) = false with every allow* setting on; the front door would refuse a capability the config enables", capability)
		}
		o.ApplyRuntimeConfig(&config.RuntimeConfig{})
		if o.Allows(capability) {
			t.Errorf("Allows(%q) = true with every allow* setting off", capability)
		}
	}
}
