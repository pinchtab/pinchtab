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
	"material":{"type":"string"},
	"finish":{"type":"string"},
	"warranty":{"type":"string"}}}`

func TestResolve_LabelledValuesReadTheValueNotTheLabel(t *testing.T) {
	res := Resolve(mustSchema(t, kvSchema), loadSnapshot(t, "extract-kv.json"), Options{})

	want := map[string]any{"sku": "AB-1", "inStock": true, "weight": 2.5, "color": "blue", "material": "cotton", "finish": "matte"}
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

func TestResolve_ValueWrappedInsideTheValueNodeIsReadFromItsSubtree(t *testing.T) {
	nodes := loadSnapshot(t, "extract-kv.json")
	for i := range nodes {
		if nodes[i].Role == "definition" {
			nodes[i].Text = ""
		}
	}
	res := Resolve(mustSchema(t, kvSchema), nodes, Options{})

	if got := res.Data["material"]; got != "cotton" {
		t.Errorf("material = %#v (reason %q), want cotton read from the link inside the dd", got, res.Fields["material"].Reason)
	}
}
