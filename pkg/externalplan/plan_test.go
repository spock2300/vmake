package externalplan

import (
	"strings"
	"testing"
)

func TestParseAcceptsMinimalPlan(t *testing.T) {
	plan, err := Parse([]byte(`{
		"schemaVersion": 1,
		"producer": {"id": "fixture", "version": "1", "digest": "abc"},
		"targets": [{"name": "hello", "kind": "binary", "sources": ["hello.c"]}]
	}`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if plan.Producer.ID != "fixture" || len(plan.Targets) != 1 || plan.Targets[0].Name != "hello" {
		t.Fatalf("plan = %+v", plan)
	}
}

func TestParseRejectsInvalidPlans(t *testing.T) {
	cases := []struct {
		name string
		data string
		want string
	}{
		{"version", `{"schemaVersion":2,"producer":{"id":"x"},"targets":[{"name":"t","kind":"void"}]}`, "unsupported schemaVersion"},
		{"unknown field", `{"schemaVersion":1,"producer":{"id":"x"},"extra":1,"targets":[{"name":"t","kind":"void"}]}`, "unknown field"},
		{"missing producer", `{"schemaVersion":1,"producer":{},"targets":[{"name":"t","kind":"void"}]}`, "producer.id"},
		{"empty targets", `{"schemaVersion":1,"producer":{"id":"x"},"targets":[]}`, "targets must not be empty"},
		{"duplicate target", `{"schemaVersion":1,"producer":{"id":"x"},"targets":[{"name":"t","kind":"void"},{"name":"t","kind":"void"}]}`, "duplicate target"},
		{"bad kind", `{"schemaVersion":1,"producer":{"id":"x"},"targets":[{"name":"t","kind":"exe"}]}`, "unsupported kind"},
		{"hash in target name", `{"schemaVersion":1,"producer":{"id":"x"},"targets":[{"name":"gen#dbg","kind":"void"}]}`, "invalid target name"},
		{"action non void", `{"schemaVersion":1,"producer":{"id":"x"},"targets":[{"name":"t","kind":"binary","actions":[{"command":["x"],"outputs":["a"]}]}]}`, "kind void"},
		{"action no outputs", `{"schemaVersion":1,"producer":{"id":"x"},"targets":[{"name":"t","kind":"void","actions":[{"command":["x"]}]}]}`, "outputs are required"},
		{"opaque no actions", `{"schemaVersion":1,"producer":{"id":"x"},"targets":[{"name":"t","kind":"void","opaque":true}]}`, "opaque target requires actions"},
		{"trailing", `{"schemaVersion":1,"producer":{"id":"x"},"targets":[{"name":"t","kind":"void"}]} {}`, "trailing data"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.data))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Parse error = %v, want %q", err, tc.want)
			}
		})
	}
}
