package pipeline

import (
	"path/filepath"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
)

func benchRuntimeContext(b testing.TB) *RuntimeContext {
	b.Helper()
	root := b.TempDir()
	r := resolver.NewResolver(nil, filepath.Join(root, ".vmake_deps"))
	order := []string{"//app", "//mid", "//leaf", "//util"}
	r.Graph().Order = order
	r.Graph().Roots = []string{"//app"}
	r.Graph().Containers[api.LocalContainerID] = &resolver.ContainerNode{
		ID:       api.LocalContainerID,
		Kind:     resolver.SourceKindLocal,
		Dir:      root,
		Manifest: &buildscript.Manifest{},
	}
	allOptions := map[string]map[string]*api.Option{}
	globalOptions := map[string]*api.Option{}
	for _, name := range order {
		rel := name[2:]
		dir := filepath.Join(root, rel)
		src := buildscript.NewSource(name, filepath.Join(dir, "build.go"), dir, api.SourceLocal)
		src.Container = api.LocalContainerID
		src.RelPath = rel
		r.Graph().Packages[name] = resolver.NewPackageNode(name, api.LocalContainerID, rel, resolver.SourceKindLocal, src, api.NewPackage().SetName(name))
		cfgCtx := api.NewConfigContext(name)
		for _, optName := range []string{"feature_a", "feature_b", "level", "flavor"} {
			cfgCtx.Option(optName).SetType(api.OptionString).SetDefault("base")
		}
		cfgCtx.Option("enabled").SetType(api.OptionBool).SetDefault(false)
		allOptions[name] = cfgCtx.GetOptions()
	}
	globalOptions["jobs"] = api.NewConfigContext("//").GlobalOption("jobs").SetType(api.OptionInt).SetDefault(4)
	cfg := &config.ConfigFile{
		Version: config.ConfigVersion,
		Global:  &config.GlobalConfig{Options: map[string]any{"jobs": 8}},
		Entries: map[string]*config.EntryConfig{
			"//app":  {Options: map[string]any{"feature_a": "app-a", "level": "app"}},
			"//mid":  {Options: map[string]any{"feature_b": "mid-b"}},
			"//leaf": {Options: map[string]any{"level": "leaf"}},
		},
	}
	return &RuntimeContext{
		Config:        cfg,
		Resolver:      r,
		DepGraph:      r.Graph(),
		globalOptions: globalOptions,
		allOptions:    allOptions,
		Paths:         &Paths{ProjectDir: root, DepsDir: filepath.Join(root, ".vmake_deps"), CacheDir: filepath.Join(root, "cache")},
		activeNeeded:  NeededSet{"//app": true, "//mid": true, "//leaf": true, "//util": true},
	}
}

func BenchmarkEffectiveConfig(b *testing.B) {
	ctx := benchRuntimeContext(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = evaluateForPackages(ctx, nil)
	}
}

func BenchmarkPipelinePackageValues(b *testing.B) {
	ctx := benchRuntimeContext(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := evaluateForPackages(ctx, nil).PackageValues("//app"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkValuesSettled(b *testing.B) {
	ctx := benchRuntimeContext(b)
	ctx.markConfigSettled()
	if got := ctx.Values(); got == nil {
		b.Fatal("Values() = nil")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if ctx.Values() == nil {
			b.Fatal("Values() = nil")
		}
	}
}

func BenchmarkPackageValuesSettled(b *testing.B) {
	ctx := benchRuntimeContext(b)
	ctx.markConfigSettled()
	if _, err := ctx.PackageValues("//app"); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ctx.PackageValues("//app"); err != nil {
			b.Fatal(err)
		}
	}
}

func TestResolveTopologyEvaluatesAndValuesSettles(t *testing.T) {
	s := sessionFixture(t)
	ec, err := s.ctx.ResolveTopology()
	if err != nil {
		t.Fatalf("ResolveTopology: %v", err)
	}
	if ec == nil {
		t.Fatal("ResolveTopology returned nil")
	}
	if _, err := (*RuntimeContext)(nil).ResolveTopology(); err == nil {
		t.Fatal("ResolveTopology(nil) = nil error")
	}
}
