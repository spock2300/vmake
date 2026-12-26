package resolver

import (
	"slices"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func TestFilterInvalidOptionValue(t *testing.T) {
	r := NewResolver(nil, t.TempDir())
	p := api.BindNewTestPackage("//app", "").AddRequiresIf(api.Enabled("a"), "//x")
	r.graph.Packages["//app"] = &PackageNode{ID: "//app", Container: "//", Kind: SourceKindLocal, Pkg: p}
	opts := map[string]*api.Option{"a": new(api.Option).SetDefault(true)}
	if _, err := r.FilterPackageDeps("//app", map[string]any{"a": "yes"}, opts); err == nil {
		t.Fatal("malformed boolean silently disabled dependency")
	}
}
func TestConditionalDependencyOrder(t *testing.T) {
	r := NewResolver(nil, t.TempDir())
	p := api.BindNewTestPackage("//app", "")
	p.AddRequiresIf(api.Enabled("a"), "//x").AddRequires("//y").AddRequiresIf(api.Any(api.Enabled("b"), api.Enabled("a")), "//x")
	p.AddRequiresBy("mode", api.Case("none"), api.Case("both", "//x", "//z"), api.Default("//z"))
	for _, id := range []string{"//app", "//x", "//y", "//z"} {
		r.graph.Packages[id] = &PackageNode{ID: id, Container: "//", Kind: SourceKindLocal}
	}
	r.graph.Packages["//app"].Pkg = p
	for _, tc := range []struct {
		a, b bool
		mode string
		want []string
	}{{false, true, "none", []string{"//y", "//x"}}, {true, true, "both", []string{"//x", "//y", "//z"}}, {false, false, "other", []string{"//y", "//z"}}} {
		got, err := r.FilterPackageDeps("//app", map[string]any{"a": tc.a, "b": tc.b, "mode": tc.mode}, nil)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%+v: %v %v", tc, got, err)
		}
	}
}
