package extract

import (
	"reflect"
	"testing"
)

const kvSchema = `{"type":"object","properties":{
	"sku":{"type":"string"},
	"inStock":{"type":"boolean"},
	"weight":{"type":"number"},
	"color":{"type":"string"},
	"warranty":{"type":"string"}}}`

func TestResolve_LabelledValuesReadTheValueNotTheLabel(t *testing.T) {
	res := Resolve(mustSchema(t, kvSchema), loadSnapshot(t, "extract-kv.json"), Options{})

	want := map[string]any{"sku": "AB-1", "inStock": true, "weight": 2.5, "color": "blue"}
	for name, value := range want {
		if got := res.Data[name]; !reflect.DeepEqual(got, value) {
			t.Errorf("%s = %#v (ref %s reason %q), want %#v", name, got, res.Fields[name].Ref, res.Fields[name].Reason, value)
		}
	}
	if got, ok := res.Data["warranty"]; ok {
		t.Errorf("warranty = %#v, want missing: the page carries the label and no value", got)
	}
	if res.Fields["warranty"].Reason == "" {
		t.Errorf("warranty carries no reason: %+v", res.Fields["warranty"])
	}
}
