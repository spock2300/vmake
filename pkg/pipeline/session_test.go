package pipeline

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
)

func sessionFixture(t *testing.T) *buildPhaseState {
	t.Helper()
	root := t.TempDir()
	r := resolver.NewResolver(nil, filepath.Join(root, ".vmake_deps"))
	r.Graph().Order = []string{"//app", "//dep"}
	r.Graph().Roots = []string{"//app"}
	r.Graph().Containers[api.LocalContainerID] = &resolver.ContainerNode{
		ID:       api.LocalContainerID,
		Kind:     resolver.SourceKindLocal,
		Dir:      root,
		Manifest: &buildscript.Manifest{},
	}
	for _, name := range r.Graph().Order {
		rel := strings.TrimPrefix(name, "//")
		dir := filepath.Join(root, rel)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "build.go"), []byte("package main\n"), 0644); err != nil {
			t.Fatal(err)
		}
		src := buildscript.NewSource(name, filepath.Join(dir, "build.go"), dir, api.SourceLocal)
		src.Container = api.LocalContainerID
		src.RelPath = rel
		r.Graph().Packages[name] = resolver.NewPackageNode(name, api.LocalContainerID, rel, resolver.SourceKindLocal, src, api.NewPackage().SetName(name))
	}
	ctx := &RuntimeContext{Config: emptyConfig(), Resolver: r, DepGraph: r.Graph(), Paths: &Paths{ProjectDir: root, DepsDir: filepath.Join(root, ".vmake_deps"), CacheDir: filepath.Join(root, "cache")}}
	tc := testToolchain()
	s := newBuildPhaseState(ctx, BuildOptions{Jobs: 2})
	s.cfg = makeBuildConfig(ctx, tc, tc.Name)
	s.needed = map[string]bool{"//app": true, "//dep": true}
	s.computeDirsAndOptions(t)
	return s
}

func TestSessionSharesToolProbesAcrossBuildPhases(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell compiler wrapper")
	}
	s := sessionFixture(t)
	countFile := filepath.Join(t.TempDir(), "probes")
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'" }
	for _, tool := range []*string{&s.cfg.Tc.Tools.CC, &s.cfg.Tc.Tools.CXX, &s.cfg.Tc.Tools.AR} {
		path := filepath.Join(s.ctx.Paths.ProjectDir, filepath.Base(*tool))
		body := "#!/bin/sh\nprintf '%s\\n' \"$0 $*\" >> " + quote(countFile) + "\nprintf 'compiler 1.0\\n'\n"
		if err := os.WriteFile(path, []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
		*tool = path
	}
	s.ctx.DepGraph.Packages["//dep"].Pkg.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("generate").SetKind(api.TargetVoid)
	})
	s.ctx.DepGraph.Packages["//app"].Pkg.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid).AddDeps("//dep:generate")
	})
	if err := s.prepareAllPackages(); err != nil {
		t.Fatal(err)
	}
	if err := s.executeOnBuild(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.buildAndRunPipeline(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(countFile)
	if err != nil {
		t.Fatal(err)
	}
	counts := make(map[string]int)
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		counts[filepath.Base(fields[0])]++
	}
	for _, compiler := range []string{"cc", "c++"} {
		if count := counts[compiler]; count != 1 {
			t.Fatalf("%s probed %d times across preparation, declarations, and main build: %s", compiler, count, data)
		}
	}
}

func TestSessionPackageBindingValuesDoNotMutateConfiguration(t *testing.T) {
	s := sessionFixture(t)
	entry := &config.EntryConfig{}
	config.SetEntry(s.ctx.Config, "//dep", entry)
	base := maps.Clone(s.cfg.GlobalValues)
	before := maps.Clone(base)
	values, err := s.packageBindingValues("//dep", base)
	if err != nil {
		t.Fatal(err)
	}
	if entry.Options != nil || !reflect.DeepEqual(base, before) || len(s.bindings) != 0 {
		t.Fatal("configuration resolution mutated its inputs or created a binding")
	}
	values[api.ToolchainOptionName] = "changed"
	if !reflect.DeepEqual(base, before) {
		t.Fatal("resolved values alias the inherited scope")
	}
}

func TestDeclareTargetsReturnsScriptErrorAndRestoresState(t *testing.T) {
	s := sessionFixture(t)
	pkg := s.ctx.DepGraph.Packages["//app"].Pkg
	pkg.OnBuild(func(ctx *api.BuildContext) { ctx.Target("app").AddDeps("invalid:") })
	before, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	_, err = DeclareTargets(s.ctx, "//app", s.pkgDirs["//app"], s.cfg.Tc, s.cfg.GlobalValues)
	var scriptError *api.BuildScriptError
	if !errors.As(err, &scriptError) {
		t.Fatalf("script error was not returned: %v", err)
	}
	after, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if after != before || pkg.DryRun() {
		t.Fatalf("state not restored: cwd=%s want=%s dryRun=%v", after, before, pkg.DryRun())
	}
}
