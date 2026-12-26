package config

import (
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func TestInferCompoundConditions(t *testing.T) {
	opts := api.NewConfigContext("//p")
	opts.Option("mode").SetType(api.OptionChoice).SetValues("a", "b", "c").SetDefault("a")
	opts.Option("flag").SetDefault(true)
	opts.Option("name").SetDefault("hello")
	u := NewSession(SessionSpec{Catalog: &Catalog{Options: map[string]map[string]*api.Option{"//p": api.BindConfigOptions(opts)}}}).Active()
	solver := search{scope: u}
	reason := func(c api.Condition) ConditionReason {
		return u.reason(&dependency{from: "//p", alternatives: []declaration{{condition: c}}}).Conditions[0]
	}
	c := reason(api.All(api.Not(api.Enabled("flag")), api.Any(api.In("mode", "b", "c"), api.Eq("mode", "c")), api.Ne("mode", "c")))
	plans := solver.condition(c, true, nil)
	if len(plans) != 1 || len(plans[0]) != 2 || plans[0][1].Value != "b" {
		t.Fatalf("combined: %+v", plans)
	}
	if got := solver.condition(reason(api.All(api.Enabled("flag"), api.Not(api.Enabled("flag")))), true, nil); len(got) != 0 {
		t.Fatalf("contradiction: %+v", got)
	}
	if got := solver.condition(reason(api.Eq("name", "hello")), false, nil); len(got) != 0 {
		t.Fatalf("invented open string: %+v", got)
	}
}
