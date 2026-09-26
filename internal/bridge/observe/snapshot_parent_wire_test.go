package observe

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/pinchtab/pinchtab/internal/browserops"
	"gopkg.in/yaml.v3"
)

func TestParentStaysOffEveryWireFormat(t *testing.T) {
	withParent := A11yNode{Ref: "e5", Role: "button", Name: "OK", Depth: 1, Parent: "e3"}
	withoutParent := withParent
	withoutParent.Parent = ""

	asJSON, err := json.Marshal(map[string]any{"nodes": []A11yNode{withParent}})
	if err != nil {
		t.Fatal(err)
	}
	asYAML, err := yaml.Marshal(map[string]any{"nodes": []A11yNode{withParent}})
	if err != nil {
		t.Fatal(err)
	}
	opsJSON, err := json.Marshal(browserops.SnapshotNode{Ref: "e5", Role: "button", Parent: "e3"})
	if err != nil {
		t.Fatal(err)
	}
	for format, out := range map[string][]byte{"json": asJSON, "yaml": asYAML, "browserops json": opsJSON} {
		if strings.Contains(strings.ToLower(string(out)), "parent") || strings.Contains(string(out), "e3") {
			t.Errorf("%s carries the parent link:\n%s", format, out)
		}
	}

	for _, format := range []string{"yaml", "json", "compact", "text"} {
		cost := nodeCost(format)
		if with, without := cost(withParent), cost(withoutParent); with != without {
			t.Errorf("%s: the parent link changed the node cost from %d to %d", format, without, with)
		}
	}
}
