package pipeline

import (
	"testing"

	"github.com/spock2300/vmake/pkg/config"
)

func TestSettledConfigIsolatedFromReaders(t *testing.T) {
	ctx := benchRuntimeContext(t)
	ctx.markConfigSettled()
	first := ctx.Values()
	first.Packages()["//app"]["feature_a"] = config.ResolvedOption{Value: "changed"}
	delete(first.Globals(), "jobs")
	first.VisibleGlobalOptions("//app")["jobs"].SetDefault(99)
	second := ctx.Values()
	if opt, ok := second.PackageOption("//app", "feature_a"); !ok || opt.Value != "app-a" {
		t.Errorf("cached feature_a = %v", opt)
	}
	if opt, ok := second.GlobalOption("jobs"); !ok || opt.Value != 8 {
		t.Errorf("cached jobs = %v", opt)
	}
	if got := second.VisibleGlobalOptions("//app")["jobs"].Default(); got != 4 {
		t.Errorf("cached jobs default = %v", got)
	}
}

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
