package pipeline

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestPackageVisibilityConfigCallbacks(t *testing.T) {
	for _, test := range []struct {
		name        string
		conditional bool
		value       bool
	}{
		{name: "OnConfig", value: true},
		{name: "When enabled", conditional: true, value: true},
		{name: "When disabled", conditional: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			r := resolver.NewResolver(nil, root)
			r.Graph().Order = []string{"//dependency", "//app"}
			for _, name := range r.Graph().Order {
				r.Graph().Packages[name] = resolver.NewPackageNode(name, "//", name[2:], resolver.SourceKindLocal,
					buildscript.NewSource(name, filepath.Join(root, "build.go"), root, false),
					api.BindNewTestPackage(name, ""))
			}
			app := r.Graph().Packages["//app"].Pkg
			app.OnConfig(func(ctx *api.ConfigContext) {
				if test.conditional {
					ctx.Option("hidden").SetType(api.OptionBool).SetDefault(false)
					ctx.When(api.Enabled("hidden"), func(ctx *api.ConfigContext) {
						ctx.SetDefaultVisibilityHidden()
					})
				} else {
					ctx.SetDefaultVisibilityHidden()
				}
			})
			cfg := emptyConfig()
			if test.conditional {
				config.SetEntry(cfg, "//app", &config.EntryConfig{Options: map[string]any{"hidden": test.value}})
			}
			ctx := &RuntimeContext{Resolver: r, DepGraph: r.Graph(), Config: cfg}
			_, _, globalHash := aggregateGlobalFlags(ctx, map[string]bool{"//app": true})
			if err := ApplyConfigured(ctx); err != nil {
				t.Fatal(err)
			}
			if packageVisibilityHidden(ctx, "//app") != test.value {
				t.Errorf("application hidden = %v, want %v", packageVisibilityHidden(ctx, "//app"), test.value)
			}
			if packageVisibilityHidden(ctx, "//dependency") {
				t.Error("application policy changed dependency visibility")
			}
			for name, flags := range ctx.Workspace().staticFacts.configGlobalFlags {
				if !reflect.DeepEqual(flags, api.BindGlobalFlags{}) {
					t.Errorf("%s leaked visibility into static global flags: %+v", name, flags)
				}
			}
			for name, flags := range ctx.ruleGlobalFlags {
				if !reflect.DeepEqual(flags, api.BindGlobalFlags{}) {
					t.Errorf("%s leaked visibility into rule global flags: %+v", name, flags)
				}
			}
			if _, _, got := aggregateGlobalFlags(ctx, map[string]bool{"//app": true}); got != globalHash {
				t.Errorf("configuration changed global flags hash: %s -> %s", globalHash, got)
			}
		})
	}
}

func TestPackageVisibilityCacheIsolation(t *testing.T) {
	for _, test := range []struct {
		name string
		kind resolver.SourceKind
		git  bool
	}{
		{name: "local", kind: resolver.SourceKindLocal},
		{name: "local SetGit", kind: resolver.SourceKindLocal, git: true},
		{name: "registry", kind: resolver.SourceKindRegistry, git: true},
		{name: "native", kind: resolver.SourceKindNative},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			app := localNode("//app", "//dependency")
			remote := test.kind != resolver.SourceKindLocal
			container := "repo/dependency"
			depID := "repo/dependency"
			if test.kind == resolver.SourceKindLocal {
				container = "//"
				depID = "//dependency"
			} else if test.kind == resolver.SourceKindRegistry {
				container = "repo"
			}
			dependency := resolver.NewPackageNode(depID, container, "", test.kind,
				buildscript.NewSource(depID, filepath.Join(root, "build.go"), root, remote),
				api.BindNewTestPackage(depID, ""))
			if test.git {
				dependency.Pkg.SetGit("https://example.invalid/dependency.git")
			}
			r := resolver.NewResolver(nil, root)
			if test.kind == resolver.SourceKindNative {
				r.Graph().Containers[container] = &resolver.ContainerNode{
					ID:      container,
					Repo:    "repo",
					Kind:    resolver.SourceKindNative,
					URL:     "https://example.invalid/dependency.git",
					Version: "1.0",
					Commit:  "commit",
				}
			}
			r.Graph().Packages = map[string]*resolver.PackageNode{"//app": app, depID: dependency}
			s := newBuildPhaseState(&RuntimeContext{Resolver: r, DepGraph: r.Graph()}, BuildOptions{})
			s.needed = map[string]bool{"//app": true, depID: true}
			s.globalFlagsHash = "global-flags"
			s.containerVersions[container] = "1.0"
			s.containerCommits[container] = "commit"
			s.sourceVersions[depID] = "1.0"
			s.sourceCommits[depID] = "commit"
			before, err := s.buildPkgKeyExtra()
			if err != nil {
				t.Fatal(err)
			}
			s.ctx.facts().visibilityHidden = map[string]bool{"//app": true}
			after, err := s.buildPkgKeyExtra()
			if err != nil {
				t.Fatal(err)
			}
			if before["//app"] == after["//app"] {
				t.Error("application visibility change reused its cache identity")
			}
			if before[depID] != after[depID] {
				t.Error("application visibility change invalidated dependency cache")
			}
			if got := packageFlagsHash(s.ctx, s.globalFlagsHash, depID, dependency); got != s.globalFlagsHash {
				t.Errorf("package without hidden changed existing flags hash: %q", got)
			}
			s.ctx.facts().visibilityHidden[depID] = true
			ownPolicy, err := s.buildPkgKeyExtra()
			if err != nil {
				t.Fatal(err)
			}
			if ownPolicy[depID] == after[depID] || ownPolicy["//app"] != after["//app"] {
				t.Error("dependency policy must invalidate only its own cache")
			}
			s.globalFlagsHash = "changed-global-flags"
			globalChange, err := s.buildPkgKeyExtra()
			if err != nil {
				t.Fatal(err)
			}
			for name := range s.needed {
				if globalChange[name] == ownPolicy[name] {
					t.Errorf("global flag change reused %s cache identity", name)
				}
			}
		})
	}
}

func TestPackageVisibilityBuildAndInspectKeys(t *testing.T) {
	tc, err := toolchain.GetManager().GetToolchain("host")
	if err != nil {
		t.Fatal(err)
	}
	tools, err := build.ResolveTools(tc, api.Platform{})
	if err != nil {
		t.Skipf("host toolchain unavailable: %v", err)
	}
	root := t.TempDir()
	r := resolver.NewResolver(nil, filepath.Join(root, "deps"))
	r.Graph().Order = []string{"//dependency", "//app"}
	r.Graph().Roots = []string{"//app"}
	for _, name := range r.Graph().Order {
		rel := name[2:]
		dir := filepath.Join(root, rel)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "build.go")
		if err := os.WriteFile(path, []byte("package main\n"), 0644); err != nil {
			t.Fatal(err)
		}
		r.Graph().Packages[name] = resolver.NewPackageNode(name, "//", rel, resolver.SourceKindLocal,
			buildscript.NewSource(name, path, dir, false), api.BindNewTestPackage(name, ""))
	}
	app := r.Graph().Packages["//app"]
	app.Deps = []string{"//dependency"}
	api.NewConfigContextWithPackage("//app", app.Pkg).SetDefaultVisibilityHidden()
	ctx := &RuntimeContext{
		Resolver: r, DepGraph: r.Graph(), Config: emptyConfig(),
		Paths: &Paths{DepsDir: filepath.Join(root, "deps"), CacheDir: filepath.Join(root, "cache")},
	}
	s := newBuildPhaseState(ctx, BuildOptions{})
	s.cfg = makeBuildConfig(evaluateForPackages(ctx, nil), tc, "host")
	s.needed = map[string]bool{"//app": true, "//dependency": true}
	s.globalFlagsHash = build.HashGlobalFlags([4][]string{})
	s.computeDirsAndOptions(t)
	if err := s.prepareAllPackages(); err != nil {
		t.Fatal(err)
	}
	insp, err := InspectWithOptions(ctx, InspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	extra, err := s.buildPkgKeyExtra()
	if err != nil {
		t.Fatal(err)
	}
	for name := range s.needed {
		if !reflect.DeepEqual(insp.pkgDirs[name], s.pkgDirs[name]) {
			t.Errorf("%s inspection directories differ from build: %+v, %+v", name, insp.pkgDirs[name], s.pkgDirs[name])
		}
		want := build.BuildKey(tools.CCKey(), s.cfg.axesKey(), s.allPkgOptions[name], extra[name])
		if got := filepath.Base(s.pkgDirs[name].BuildDir); got != build.KeyDir(want) {
			t.Errorf("%s directory key = %s, scheduler key = %s", name, got, want)
		}
	}
}
