package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestCrossUnitConfigureDepsAppliesToDepsAndClean(t *testing.T) {
	skipWithoutHostTools(t)
	root := t.TempDir()
	appDir := filepath.Join(root, "app")
	bootDir := filepath.Join(root, "boot")
	extraDir := filepath.Join(root, "extra")
	for _, d := range []string{appDir, bootDir, extraDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "build.go"), []byte("package main\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	r := resolver.NewResolver(nil, root)
	app := localNode("//app")
	app.Source.Dir = appDir
	app.Pkg.OnConfig(func(c *api.ConfigContext) {
		c.SetCompilerIndependent(true)
		c.RequireUnit("boot")
	})
	app.Pkg.OnConfigureDeps(func(c *api.DepConfigContext) {
		c.SetDefault("@boot://boot", "with_extra", true)
	})
	app.Pkg.OnBuild(func(c *api.BuildContext) {
		c.Target("app").SetKind(api.TargetVoid)
	})

	boot := localNode("//boot")
	boot.Source.Dir = bootDir
	boot.Deps = []string{"//extra"}
	boot.Pkg.OnConfig(func(c *api.ConfigContext) {
		c.SetCompilerIndependent(true)
		c.Option("with_extra").SetDefault(false)
	})
	boot.Pkg.AddRequiresIf(api.Enabled("with_extra"), "//extra")
	boot.Pkg.OnBuild(func(c *api.BuildContext) {
		c.Target("boot").SetKind(api.TargetVoid)
	})

	extra := localNode("//extra")
	extra.Source.Dir = extraDir
	extra.Pkg.OnConfig(func(c *api.ConfigContext) {
		c.SetCompilerIndependent(true)
	})
	extra.Pkg.OnBuild(func(c *api.BuildContext) {
		c.Target("extra").SetKind(api.TargetVoid)
	})

	g := r.Graph()
	g.Packages["//app"] = app
	g.Packages["//boot"] = boot
	g.Packages["//extra"] = extra
	g.Order = []string{"//extra", "//boot", "//app"}
	g.Roots = []string{"//boot", "//app"}

	bootUnit := &config.ResolvedUnit{Name: "boot", Roots: []string{"//boot"}, Install: false, Config: emptyConfig()}
	appUnit := &config.ResolvedUnit{Name: "app", Roots: []string{"//app"}, Install: true, Config: emptyConfig()}
	resolved := &config.ResolvedProjectConfig{
		MultiUnit: true,
		Leaf:      emptyConfig(),
		Units:     []*config.ResolvedUnit{appUnit, bootUnit},
		UnitMap:   map[string]*config.ResolvedUnit{"app": appUnit, "boot": bootUnit},
		UnitOrder: []string{"app", "boot"},
	}

	newCtx := func() *RuntimeContext {
		return &RuntimeContext{
			WorkDir:        root,
			Config:         emptyConfig(),
			ResolvedConfig: resolved,
			Resolver:       r,
			DepGraph:       g,
			Paths: &Paths{
				ProjectDir: root,
				DepsDir:    filepath.Join(root, ".vmake_deps"),
				CacheDir:   filepath.Join(root, "cache"),
			},
		}
	}

	needed, err := resolveProjectNeeded(newCtx(), false, false)
	if err != nil {
		t.Fatalf("resolveProjectNeeded: %v", err)
	}
	if !needed["//extra"] {
		t.Fatalf("resolveProjectNeeded = %v, want //extra via cross-unit SetDefault", needed)
	}

	proj, err := InspectProject(newCtx(), ProjectInspectOptions{
		Inspect:        InspectOptions{FilterDeps: true},
		IncludeTargets: false,
	})
	if err != nil {
		t.Fatalf("InspectProject: %v", err)
	}
	bootView, ok := proj.UnitMap["boot"].Inspection.Package("//boot")
	if !ok || bootView.Dirs == nil || bootView.Dirs.BuildDir == "" {
		t.Fatalf("boot build dir missing: %+v", bootView)
	}
	if err := os.MkdirAll(bootView.Dirs.BuildDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bootView.Dirs.BuildDir, "marker"), []byte("ok"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := RunCleanUnits(newCtx(), CleanOptions{ProjectOpened: true, Units: []string{"boot"}}); err != nil {
		t.Fatalf("RunCleanUnits: %v", err)
	}
	if _, err := os.Stat(bootView.Dirs.BuildDir); !os.IsNotExist(err) {
		t.Fatalf("RunCleanUnits missed derived-option build dir %s: %v", bootView.Dirs.BuildDir, err)
	}
}

func TestValidateConfigStrictMultiUnitDoesNotTriggerToolchainInstall(t *testing.T) {
	root := t.TempDir()
	r := resolver.NewResolver(nil, root)
	app := localNode("//app")
	app.Source.Dir = root
	app.Pkg.OnBuild(func(c *api.BuildContext) {
		c.Target("app").SetKind(api.TargetBinary)
	})
	g := r.Graph()
	g.Packages["//app"] = app
	g.Order = []string{"//app"}
	g.Roots = []string{"//app"}

	mgr := toolchain.BindNewManager()
	installTriggered := false
	mgr.SetOnMissing("missing-cross-tc", func(name string) (*toolchain.Toolchain, error) {
		installTriggered = true
		return &toolchain.Toolchain{
			Name:  name,
			Tools: toolchain.Tools{CC: "cc", CXX: "c++", AR: "ar", LD: "cc"},
		}, nil
	})

	uCfg := emptyConfig()
	uCfg.Global.Toolchain = "missing-cross-tc"
	appUnit := &config.ResolvedUnit{Name: "app", Roots: []string{"//app"}, Install: true, Config: uCfg}
	resolved := &config.ResolvedProjectConfig{
		MultiUnit: true,
		Leaf:      emptyConfig(),
		Units:     []*config.ResolvedUnit{appUnit},
		UnitMap:   map[string]*config.ResolvedUnit{"app": appUnit},
		UnitOrder: []string{"app"},
	}

	ctx := &RuntimeContext{
		WorkDir:        root,
		Config:         emptyConfig(),
		ResolvedConfig: resolved,
		Resolver:       r,
		DepGraph:       g,
		Toolchains:     mgr,
		Paths: &Paths{
			ProjectDir: root,
			DepsDir:    filepath.Join(root, ".vmake_deps"),
			CacheDir:   filepath.Join(root, "cache"),
		},
	}

	issues, err := ValidateConfigStrict(ctx)
	if err != nil {
		t.Fatalf("ValidateConfigStrict err: %v", err)
	}
	if installTriggered {
		t.Fatal("ValidateConfigStrict triggered onMissing toolchain installation on multi-unit config")
	}
	if len(issues) == 0 || !strings.Contains(strings.Join(issues, "\n"), "missing-cross-tc") {
		t.Fatalf("ValidateConfigStrict issues = %v, want missing-cross-tc diagnostic", issues)
	}
}

func registerNodes(r *resolver.Resolver, pkgs map[string]*resolver.PackageNode, order []string) *resolver.Graph {
	g := r.Graph()
	for k, v := range pkgs {
		g.Packages[k] = v
	}
	g.Order = order
	return g
}

func TestMultiUnitExplainWithOverrideSupportsGoalAndCheck(t *testing.T) {
	skipWithoutHostTools(t)
	root := t.TempDir()
	for _, sub := range []string{"fw", "app", "opt"} {
		dir := filepath.Join(root, sub)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "build.go"), []byte("package main\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	r := resolver.NewResolver(nil, root)
	fw := localNode("//fw")
	fw.Source.Dir = filepath.Join(root, "fw")
	fw.Pkg.OnConfig(func(c *api.ConfigContext) {
		c.SetCompilerIndependent(true)
		c.RequireUnit("app")
	})

	app := localNode("//app")
	app.Source.Dir = filepath.Join(root, "app")
	app.Deps = []string{"//opt"}
	app.Pkg.AddRequiresIf(api.Enabled("enable_opt"), "//opt")
	app.Pkg.OnConfig(func(c *api.ConfigContext) {
		c.SetCompilerIndependent(true)
		c.Option("enable_opt").SetDefault(false)
	})

	opt := localNode("//opt")
	opt.Source.Dir = filepath.Join(root, "opt")
	opt.Pkg.OnConfig(func(c *api.ConfigContext) {
		c.SetCompilerIndependent(true)
	})

	g := registerNodes(r, map[string]*resolver.PackageNode{"//fw": fw, "//app": app, "//opt": opt}, []string{"//opt", "//app", "//fw"})
	g.Roots = []string{"//fw"}

	appCfg := emptyConfig()
	appCfg.SetOption("//app", "enable_opt", true)
	fwUnit := &config.ResolvedUnit{
		Name:    "fw",
		Roots:   []string{"//fw"},
		Install: true,
		Config:  emptyConfig(),
		Leaf:    emptyConfig(),
		Tiers:   []config.ConfigTier{{Source: config.ProvenanceUnit, Config: emptyConfig()}},
	}
	appUnit := &config.ResolvedUnit{
		Name:   "app",
		Roots:  []string{"//app"},
		Config: appCfg.Clone(),
		Leaf:   appCfg.Clone(),
		Tiers:  []config.ConfigTier{{Source: config.ProvenanceUnit, Config: appCfg.Clone()}},
	}
	leaf := emptyConfig()
	leaf.HasUnitsField = true
	leaf.Units = map[string]*config.UnitConfig{
		"fw":  {Roots: []string{"//fw"}, Install: new(true)},
		"app": {Roots: []string{"//app"}, Entries: appCfg.Clone().Entries},
	}
	resolved := &config.ResolvedProjectConfig{
		MultiUnit: true,
		Leaf:      leaf,
		Units:     []*config.ResolvedUnit{fwUnit, appUnit},
		UnitMap:   map[string]*config.ResolvedUnit{"fw": fwUnit, "app": appUnit},
		UnitOrder: []string{"fw", "app"},
	}

	ctx := &RuntimeContext{
		WorkDir:        root,
		Config:         leaf.Clone(),
		ResolvedConfig: resolved,
		Resolver:       r,
		DepGraph:       g,
		Paths: &Paths{
			ProjectDir: root,
			DepsDir:    filepath.Join(root, ".vmake_deps"),
			CacheDir:   filepath.Join(root, "cache"),
		},
	}
	if _, err := ctx.Workspace().ApplyEphemeralOverrides([]EphemeralOverride{
		{Pkg: "//app", Opt: "enable_opt", Raw: "false"},
	}); err != nil {
		t.Fatalf("ApplyEphemeralOverrides: %v", err)
	}
	if err := ApplyConfigured(ctx); err != nil {
		t.Fatalf("ApplyConfigured: %v", err)
	}

	sess := ctx.Workspace().InteractiveSession()
	appScope := sess.Scope("app")
	if appScope == nil {
		t.Fatal("missing app scope")
	}
	analysis, err := appScope.Analyze(context.Background(), "//opt", true)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if analysis.Status != config.StatusSuggestions || len(analysis.Suggestions) == 0 {
		t.Fatalf("Analyze with broadcast -s override = %+v, want unblocked suggestion", analysis)
	}
	if err := appScope.CheckAnalysis(context.Background(), &analysis); err != nil {
		t.Fatalf("CheckAnalysis: %v", err)
	}
	if analysis.Suggestions[0].Check != config.CheckPassed {
		t.Fatalf("suggestion check = %+v, want CheckPassed", analysis.Suggestions[0])
	}
}

func TestCheckDraftKConfigsDetectsCrossUnitDerivedPackageConflict(t *testing.T) {
	root := t.TempDir()
	kpkgDir := filepath.Join(root, "kpkg")
	for _, sub := range []string{"fw", "sub", "kpkg"} {
		dir := filepath.Join(root, sub)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "build.go"), []byte("package main\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(kpkgDir, "Kconfig"), []byte("config FOO\n\tbool \"Foo\"\n"), 0644); err != nil {
		t.Fatal(err)
	}

	r := resolver.NewResolver(nil, root)
	fw := localNode("//fw")
	fw.Source.Dir = filepath.Join(root, "fw")
	fw.Deps = []string{"//kpkg"}
	fw.Pkg.AddRequires("//kpkg")
	fw.Pkg.OnConfig(func(c *api.ConfigContext) {
		c.RequireUnit("sub")
	})
	fw.Pkg.OnConfigureDeps(func(c *api.DepConfigContext) {
		c.SetDefault("@sub://sub", "use_kpkg", true)
	})

	sub := localNode("//sub")
	sub.Source.Dir = filepath.Join(root, "sub")
	sub.Deps = []string{"//kpkg"}
	sub.Pkg.AddRequiresIf(api.Enabled("use_kpkg"), "//kpkg")
	sub.Pkg.OnConfig(func(c *api.ConfigContext) {
		c.Option("use_kpkg").SetDefault(false)
	})

	kpkg := localNode("//kpkg")
	kpkg.Source.Dir = kpkgDir
	kpkg.Pkg.OnConfig(func(c *api.ConfigContext) {
		c.KConfig("Kconfig").SetSrcDir(kpkgDir).SetConfigPath(".config")
	})

	g := registerNodes(r, map[string]*resolver.PackageNode{"//fw": fw, "//sub": sub, "//kpkg": kpkg}, []string{"//kpkg", "//sub", "//fw"})
	g.Roots = []string{"//fw"}

	fwCfg := emptyConfig()
	fwCfg.Entries["//kpkg"] = &config.EntryConfig{KConfig: "CONFIG_FOO=y\n"}
	subCfg := emptyConfig()
	subCfg.Entries["//kpkg"] = &config.EntryConfig{KConfig: "# CONFIG_FOO is not set\n"}

	fwUnit := &config.ResolvedUnit{Name: "fw", Roots: []string{"//fw"}, Install: true, Config: fwCfg, Leaf: fwCfg.Clone()}
	subUnit := &config.ResolvedUnit{Name: "sub", Roots: []string{"//sub"}, Config: subCfg, Leaf: subCfg.Clone()}
	resolved := &config.ResolvedProjectConfig{
		MultiUnit: true,
		Leaf:      emptyConfig(),
		Units:     []*config.ResolvedUnit{fwUnit, subUnit},
		UnitMap:   map[string]*config.ResolvedUnit{"fw": fwUnit, "sub": subUnit},
		UnitOrder: []string{"fw", "sub"},
	}

	ctx := &RuntimeContext{
		WorkDir:        root,
		Config:         emptyConfig(),
		ResolvedConfig: resolved,
		Resolver:       r,
		DepGraph:       g,
	}
	if err := ApplyConfigured(ctx); err != nil {
		t.Fatalf("ApplyConfigured: %v", err)
	}
	err := checkDraftKConfigs(ctx, resolved)
	if err == nil || !strings.Contains(err.Error(), "conflicting Kconfig .config content") {
		t.Fatalf("checkDraftKConfigs err = %v, want conflicting Kconfig .config content", err)
	}
}

func TestSourceOnlyConditionalSourceRequiresAllowsDeclaredPackageOption(t *testing.T) {
	skipWithoutHostTools(t)
	root := t.TempDir()
	for _, sub := range []string{"hosttests", "can", "can_uds"} {
		dir := filepath.Join(root, sub)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "build.go"), []byte("package main\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	r := resolver.NewResolver(nil, root)
	hostTests := localNode("//hosttests")
	hostTests.Source.Dir = filepath.Join(root, "hosttests")
	hostTests.SourceDeps = []string{"//can"}
	hostTests.Pkg.AddSourceRequires("//can")
	hostTests.Pkg.OnConfig(func(c *api.ConfigContext) {
		c.SetHostPackage(true)
		c.SetCompilerIndependent(true)
	})

	can := localNode("//can")
	can.Source.Dir = filepath.Join(root, "can")
	can.SourceOnly = true
	can.SourceDeps = []string{"//can_uds"}
	can.Pkg.OnConfig(func(c *api.ConfigContext) {
		c.Option("iso14229").SetDefault(false)
	})
	can.Pkg.AddSourceRequiresIf(api.Enabled("iso14229"), "//can_uds")

	canUDS := localNode("//can_uds")
	canUDS.Source.Dir = filepath.Join(root, "can_uds")
	canUDS.SourceOnly = true

	g := registerNodes(r, map[string]*resolver.PackageNode{
		"//hosttests": hostTests,
		"//can":       can,
		"//can_uds":   canUDS,
	}, []string{"//can_uds", "//can", "//hosttests"})
	g.Roots = []string{"//hosttests"}

	ctx := &RuntimeContext{
		WorkDir:  root,
		Config:   emptyConfig(),
		Resolver: r,
		DepGraph: g,
		Paths: &Paths{
			ProjectDir: root,
			DepsDir:    filepath.Join(root, ".vmake_deps"),
			CacheDir:   filepath.Join(root, "cache"),
		},
	}
	if err := ApplyConfigured(ctx); err != nil {
		t.Fatalf("ApplyConfigured failed on SourceOnly AddSourceRequiresIf: %v", err)
	}
	if _, exposed := ctx.facts().options["//can"]; exposed {
		t.Fatal("SourceOnly package options must not leak into active workspace options")
	}
	issues, err := ValidateConfigStrict(ctx)
	if err != nil || len(issues) != 0 {
		t.Fatalf("ValidateConfigStrict issues=%v err=%v", issues, err)
	}
}
