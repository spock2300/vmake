package pipeline

import "testing"

func TestResolveNeededInvalidatesSettledValues(t *testing.T) {
	ctx := benchRuntimeContext(t)
	ctx.activeNeeded = NeededSet{"//util": true}
	ctx.markConfigSettled()
	before := ctx.Values()
	needed, err := resolveNeeded(ctx, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if after := ctx.Values(); before == after || !after.ActivePackages()["//app"] || !needed["//app"] {
		t.Fatalf("Values() after resolveNeeded does not reflect the new package set: %v", after.ActivePackages())
	}
}

func TestValuesAreCachedOnlyAfterTheTopologySettles(t *testing.T) {
	ctx := benchRuntimeContext(t)
	eager := ctx.Values()
	if ctx.settledConfig != nil {
		t.Fatal("Values() cached before the topology settled")
	}
	ctx.markConfigSettled()
	if got := ctx.Values(); got != ctx.Values() {
		t.Fatal("Values() evaluated twice after the topology settled")
	}
	if ctx.Values() == eager {
		t.Fatal("Values() returned the pre-settle evaluation after settling")
	}

	ctx.Config.Entries["//app"].Options["feature_a"] = "changed"
	if got, _ := ctx.Values().PackageValues("//app"); got["feature_a"] != "app-a" {
		t.Fatalf("cached feature_a = %v, want app-a before invalidation", got["feature_a"])
	}
	ctx.invalidateConfigValues()
	if got, _ := ctx.Values().PackageValues("//app"); got["feature_a"] != "changed" {
		t.Fatalf("feature_a = %v, want changed after invalidation", got["feature_a"])
	}
}
