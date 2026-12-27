package pipeline

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func newHostPackageContext(t *testing.T, pkgName string, setup func(*api.ConfigContext)) (*RuntimeContext, *resolver.PackageNode) {
	t.Helper()
	root := t.TempDir()
	r := resolver.NewResolver(nil, root)
	node := localNode(pkgName)
	node.Source.Dir = root
	r.Graph().Packages[pkgName] = node
	r.Graph().Order = []string{pkgName}
	cfgCtx := api.NewConfigContextWithPackage(pkgName, node.Pkg)
	cfgCtx.SetHostPackage(true)
	if setup != nil {
		setup(cfgCtx)
	}
	ctx := &RuntimeContext{Config: emptyConfig(), Resolver: r, DepGraph: r.Graph(), Paths: &Paths{ProjectDir: root, DepsDir: filepath.Join(root, ".vmake_deps"), CacheDir: filepath.Join(root, "cache")}, staticFacts: &staticPackageFacts{options: map[string]map[string]*api.Option{pkgName: api.BindConfigOptions(cfgCtx)}, globalOptions: map[string]*api.Option{}, hostFlags: map[string]bool{pkgName: true}}}
	return ctx, node
}

func TestHostPackagePlatformAndToolchainIsolation(t *testing.T) {
	crossTC := registerTargetDefaultsToolchain(t, "host-iso-cross", "none", "arm-none-eabi")
	hostCompatTC := registerTargetDefaultsToolchain(t, "host-iso-compat", "", "")
	foreignOSTC := registerTargetDefaultsToolchain(t, "host-iso-foreign-os", "none", "")
	foreignTripleTC := registerTargetDefaultsToolchain(t, "host-iso-foreign-triple", "", "arm-none-eabi")

	ctx, _ := newHostPackageContext(t, "//tool", nil)
	ctx.Config.Global.Toolchain = crossTC
	ctx.Config.Global.Options = map[string]any{
		api.TargetOSOptionName:     "none",
		api.TargetTripleOptionName: "arm-none-eabi",
	}
	ctx.chipProfile = api.ChipProfile{
		Name:               "stm32h7",
		PreferredToolchain: crossTC,
		TargetOS:           "none",
		TargetTriple:       "arm-none-eabi",
	}

	if got := evaluateForPackages(ctx, nil).PackageToolchain("//tool"); got != "host" {
		t.Fatalf("PackageToolchain = %q, want host", got)
	}
	platform, err := PackagePlatform(ctx, "//tool")
	if err != nil {
		t.Fatalf("PackagePlatform: %v", err)
	}
	wantPlatform := api.Platform{OS: runtime.GOOS, Triple: ""}
	if platform != wantPlatform {
		t.Fatalf("PackagePlatform = %+v, want %+v", platform, wantPlatform)
	}
	if err := ValidateConfigValues(ctx, NeededSet{"//tool": true}); err != nil {
		t.Fatalf("ValidateConfigValues default host: %v", err)
	}

	// Host-compatible toolchain override is allowed.
	config.SetEntry(ctx.Config, "//tool", &config.EntryConfig{
		Options: map[string]any{api.ToolchainOptionName: hostCompatTC},
	})
	if err := ValidateConfigValues(ctx, NeededSet{"//tool": true}); err != nil {
		t.Fatalf("ValidateConfigValues host-compatible override: %v", err)
	}
	if got := evaluateForPackages(ctx, nil).PackageToolchain("//tool"); got != hostCompatTC {
		t.Fatalf("PackageToolchain override = %q, want %q", got, hostCompatTC)
	}

	// Foreign target_os toolchain is rejected.
	config.SetEntry(ctx.Config, "//tool", &config.EntryConfig{
		Options: map[string]any{api.ToolchainOptionName: foreignOSTC},
	})
	if err := ValidateConfigValues(ctx, NeededSet{"//tool": true}); err == nil || !strings.Contains(err.Error(), "host package") {
		t.Fatalf("foreign target_os toolchain err = %v, want host package rejection", err)
	}

	// Foreign target_triple toolchain is rejected.
	config.SetEntry(ctx.Config, "//tool", &config.EntryConfig{
		Options: map[string]any{api.ToolchainOptionName: foreignTripleTC},
	})
	if err := ValidateConfigValues(ctx, NeededSet{"//tool": true}); err == nil || !strings.Contains(err.Error(), "host package") {
		t.Fatalf("foreign target_triple toolchain err = %v, want host package rejection", err)
	}

	// Explicit target_os on host package is rejected.
	config.SetEntry(ctx.Config, "//tool", &config.EntryConfig{
		Options: map[string]any{api.TargetOSOptionName: "none"},
	})
	if err := ValidateConfigValues(ctx, NeededSet{"//tool": true}); err == nil || !strings.Contains(err.Error(), "host package") {
		t.Fatalf("explicit target_os err = %v, want host package rejection", err)
	}

	// Explicit target_triple on host package is rejected.
	config.SetEntry(ctx.Config, "//tool", &config.EntryConfig{
		Options: map[string]any{api.TargetTripleOptionName: "arm-none-eabi"},
	})
	if err := ValidateConfigValues(ctx, NeededSet{"//tool": true}); err == nil || !strings.Contains(err.Error(), "host package") {
		t.Fatalf("explicit target_triple err = %v, want host package rejection", err)
	}

	// Toolchain declaring target_os == runtime.GOOS with empty triple is allowed.
	sameOSTC := registerTargetDefaultsToolchain(t, "host-iso-same-os", runtime.GOOS, "")
	config.SetEntry(ctx.Config, "//tool", &config.EntryConfig{
		Options: map[string]any{api.ToolchainOptionName: sameOSTC},
	})
	if err := ValidateConfigValues(ctx, NeededSet{"//tool": true}); err != nil {
		t.Fatalf("same-host-OS toolchain rejected: %v", err)
	}
	// Package default ToolchainOption pointing to foreign toolchain is also rejected.
	ctx2, _ := newHostPackageContext(t, "//tool2", func(c *api.ConfigContext) {
		c.ToolchainOption().SetDefault(foreignOSTC)
	})
	if err := ValidateConfigValues(ctx2, NeededSet{"//tool2": true}); err == nil || !strings.Contains(err.Error(), "host package") {
		t.Fatalf("host package default foreign toolchain err = %v, want host package rejection", err)
	}
	_ = toolchain.GetManager()
}

func TestHostPackageIsolatesGlobalsAxesAndFlags(t *testing.T) {
	ctx, node := newHostPackageContext(t, "//tool", func(c *api.ConfigContext) {
		c.Option("tool_flag").SetType(api.OptionString).SetDefault("v1")
	})
	// Add a target package that declares a GlobalOption and global flags.
	appNode := localNode("//app")
	appNode.Source.Dir = t.TempDir()
	ctx.DepGraph.Packages["//app"] = appNode
	ctx.DepGraph.Order = []string{"//tool", "//app"}
	appCfg := api.NewConfigContextWithPackage("//app", appNode.Pkg)
	appCfg.GlobalOption("board_rev").SetType(api.OptionString).SetDefault("revA")
	appCfg.GlobalOption("secret_global").SetType(api.OptionString).SetDefault("s1").SetExportDefine(false)
	ctx.facts().options["//app"] = api.BindConfigOptions(appCfg)

	var err error
	ctx.facts().globalOptions, err = api.MergeGlobalOptions(ctx.facts().options, []string{"host"})
	if err != nil {
		t.Fatal(err)
	}
	ctx.Config.Global.Options = map[string]any{
		api.OptimizationOptionName: "s",
		api.DebugInfoOptionName:    "on",
		api.AssertionsOptionName:   "off",
		"board_rev":                "revB",
		"secret_global":            "s2",
	}
	ctx.Workspace().staticFacts.configGlobalFlags = map[string]api.BindGlobalFlags{
		"//app": {
			CFlags:   []string{"-mcpu=cortex-m7"},
			CxxFlags: []string{"-mcpu=cortex-m7"},
			LdFlags:  []string{"-Tstm32.ld"},
			Links:    []string{"nosys"},
		},
	}
	if err := updateGlobalMacroDefines(ctx); err != nil {
		t.Fatal(err)
	}

	// Host package should see NO global options (neither export-define nor non-export-define).
	if vis := visibleGlobalOptionsFor(ctx, node, ctx.facts().options["//tool"], ctx.facts().globalOptions); len(vis) != 0 {
		t.Fatalf("visibleGlobalOptionsFor(host) = %v, want empty", vis)
	}
	if vis := visibleGlobalValuesFor(ctx, node, ctx.facts().options["//tool"], ctx.facts().globalOptions, ProjectGlobalValues(ctx)); len(vis) != 0 {
		t.Fatalf("visibleGlobalValuesFor(host) = %v, want empty", vis)
	}

	// Host package options for build key should NOT include project global options.
	allPkgOpts := collectAllPkgOptions(ctx, NeededSet{"//tool": true, "//app": true})
	if _, leaked := allPkgOpts["//tool"]["secret_global"]; leaked {
		t.Fatalf("collectAllPkgOptions leaked secret_global into host package: %v", allPkgOpts["//tool"])
	}
	if _, leaked := allPkgOpts["//tool"][api.OptimizationOptionName]; leaked {
		t.Fatalf("collectAllPkgOptions leaked optimization into host package: %v", allPkgOpts["//tool"])
	}

	// Host package flags hash should NOT include project global flags or CONFIG_* macros.
	_, targetEff, targetHash := aggregateGlobalFlags(ctx, NeededSet{"//tool": true, "//app": true})
	hostEff, hostHash := hostGlobalFlagsFor(nil)
	if targetHash == hostHash {
		t.Fatalf("expected target global flags hash (%s) != host global flags hash (%s)", targetHash, hostHash)
	}
	if len(targetEff[0]) == 0 {
		t.Fatalf("expected target global cflags to be non-empty")
	}
	for _, f := range hostEff[0] {
		if f == "-mcpu=cortex-m7" || strings.HasPrefix(f, "-DCONFIG_BOARD_REV") {
			t.Fatalf("host global cflags leaked project flag %q: %v", f, hostEff[0])
		}
	}

	// Host build axes must be fixed to optimization=2, debug_info=false, assertions=true.
	wantHostAxes := api.BuildAxes{Optimization: "2", DebugInfo: false, Assertions: true}
	if got := api.BindHostBuildAxes(); got != wantHostAxes {
		t.Fatalf("BindHostBuildAxes() = %+v, want %+v", got, wantHostAxes)
	}

	// Host PackageConfigValues must not inherit project global options.
	vals, err := PackageConfigValues(ctx, "//tool", ProjectGlobalValues(ctx))
	if err != nil {
		t.Fatal(err)
	}
	if _, leaked := vals["board_rev"]; leaked {
		t.Fatalf("PackageConfigValues leaked board_rev into host package: %v", vals)
	}
	if vals["tool_flag"] != "v1" {
		t.Fatalf("PackageConfigValues tool_flag = %v, want v1", vals["tool_flag"])
	}
}

func TestHostPackageLazyHostToolchainValidation(t *testing.T) {
	missingTC := registerTargetDefaultsToolchain(t, "host-lazy-missing", "", "")
	tc, err := toolchain.GetManager().GetToolchain(missingTC)
	if err != nil {
		t.Fatal(err)
	}
	tc.Tools.CC = "nonexistent-vmake-cc-binary-14"
	tc.Tools.CXX = "nonexistent-vmake-cxx-binary-14"
	tc.Tools.AR = "nonexistent-vmake-ar-binary-14"

	t.Run("pure TargetVoid host package succeeds without host CC and uses stable CCKey", func(t *testing.T) {
		root := t.TempDir()
		r := resolver.NewResolver(nil, root)
		node := localNode("//tool")
		node.Source.Dir = root
		r.Graph().Packages["//tool"] = node
		r.Graph().Order = []string{"//tool"}
		r.Graph().Roots = []string{"//tool"}

		node.Pkg.OnConfig(func(cfg *api.ConfigContext) {
			cfg.SetHostPackage(true)
			cfg.ToolchainOption().SetDefault(missingTC)
		})
		var ran bool
		node.Pkg.OnBuild(func(bctx *api.BuildContext) {
			bctx.Target("gen").
				SetKind(api.TargetVoid).
				SetDefault(true).
				SetBuildFunc(func(*api.ActionContext) error {
					ran = true
					return nil
				})
		})

		ctx := &RuntimeContext{
			Config:   emptyConfig(),
			Resolver: r,
			DepGraph: r.Graph(),
			Paths:    &Paths{ProjectDir: root, DepsDir: filepath.Join(root, ".vmake_deps"), CacheDir: filepath.Join(root, "cache")},
		}
		ctx.Config.Global.Toolchain = missingTC
		if err := ApplyConfigured(ctx); err != nil {
			t.Fatalf("Configure: %v", err)
		}
		res, err := RunBuild(ctx, BuildOptions{Jobs: 1})
		if err != nil {
			t.Fatalf("RunBuild pure TargetVoid host package failed: %v", err)
		}
		if !ran {
			t.Fatal("expected TargetVoid host build func to run")
		}
		layout := res.Layouts["//tool"]
		if layout == nil || !layout.Ready {
			t.Fatalf("expected ready layout for //tool, got %+v", layout)
		}
		wantKey := build.VoidHostTools().CCKey()
		if wantKey != "host:"+runtime.GOOS+"/"+runtime.GOARCH {
			t.Fatalf("VoidHostTools().CCKey() = %q, want host:%s/%s", wantKey, runtime.GOOS, runtime.GOARCH)
		}
	})

	t.Run("non-TargetVoid host package validates host CC", func(t *testing.T) {
		root := t.TempDir()
		r := resolver.NewResolver(nil, root)
		node := localNode("//tool")
		node.Source.Dir = root
		r.Graph().Packages["//tool"] = node
		r.Graph().Order = []string{"//tool"}
		r.Graph().Roots = []string{"//tool"}

		node.Pkg.OnConfig(func(cfg *api.ConfigContext) {
			cfg.SetHostPackage(true)
			cfg.ToolchainOption().SetDefault(missingTC)
		})
		node.Pkg.OnBuild(func(bctx *api.BuildContext) {
			bctx.Target("toolbin").
				SetKind(api.TargetBinary).
				SetDefault(true)
		})

		ctx := &RuntimeContext{
			Config:   emptyConfig(),
			Resolver: r,
			DepGraph: r.Graph(),
			Paths:    &Paths{ProjectDir: root, DepsDir: filepath.Join(root, ".vmake_deps"), CacheDir: filepath.Join(root, "cache")},
		}
		ctx.Config.Global.Toolchain = missingTC
		if err := ApplyConfigured(ctx); err != nil {
			t.Fatalf("Configure: %v", err)
		}
		if _, err := RunBuild(ctx, BuildOptions{Jobs: 1}); err == nil {
			t.Fatal("expected non-TargetVoid host package with missing CC to fail")
		}
	})

	t.Run("TargetVoid host package calling act.CC() validates host CC", func(t *testing.T) {
		root := t.TempDir()
		r := resolver.NewResolver(nil, root)
		node := localNode("//tool")
		node.Source.Dir = root
		r.Graph().Packages["//tool"] = node
		r.Graph().Order = []string{"//tool"}
		r.Graph().Roots = []string{"//tool"}

		node.Pkg.OnConfig(func(cfg *api.ConfigContext) {
			cfg.SetHostPackage(true)
			cfg.ToolchainOption().SetDefault(missingTC)
		})
		node.Pkg.OnBuild(func(bctx *api.BuildContext) {
			bctx.Target("gen").
				SetKind(api.TargetVoid).
				SetDefault(true).
				SetBuildFunc(func(act *api.ActionContext) error {
					_ = act.CC()
					return nil
				})
		})

		ctx := &RuntimeContext{
			Config:   emptyConfig(),
			Resolver: r,
			DepGraph: r.Graph(),
			Paths:    &Paths{ProjectDir: root, DepsDir: filepath.Join(root, ".vmake_deps"), CacheDir: filepath.Join(root, "cache")},
		}
		ctx.Config.Global.Toolchain = missingTC
		if err := ApplyConfigured(ctx); err != nil {
			t.Fatalf("Configure: %v", err)
		}
		if _, err := RunBuild(ctx, BuildOptions{Jobs: 1}); err == nil {
			t.Fatal("expected TargetVoid host package calling act.CC() with missing CC to fail")
		}
	})

	t.Run("ValidateConfigStrict succeeds for pure TargetVoid host project without host CC", func(t *testing.T) {
		root := t.TempDir()
		r := resolver.NewResolver(nil, root)
		node := localNode("//tool")
		node.Source.Dir = root
		r.Graph().Packages["//tool"] = node
		r.Graph().Order = []string{"//tool"}
		r.Graph().Roots = []string{"//tool"}

		node.Pkg.OnConfig(func(cfg *api.ConfigContext) {
			cfg.SetHostPackage(true)
			cfg.ToolchainOption().SetDefault(missingTC)
		})
		node.Pkg.OnBuild(func(bctx *api.BuildContext) {
			bctx.Target("gen").
				SetKind(api.TargetVoid).
				SetDefault(true)
		})

		ctx := &RuntimeContext{
			WorkDir:  root,
			Config:   emptyConfig(),
			Resolver: r,
			DepGraph: r.Graph(),
			Paths:    &Paths{ProjectDir: root, DepsDir: filepath.Join(root, ".vmake_deps"), CacheDir: filepath.Join(root, "cache")},
		}
		ctx.Config.Global.Toolchain = missingTC
		if err := ApplyConfigured(ctx); err != nil {
			t.Fatalf("Configure: %v", err)
		}
		issues, err := ValidateConfigStrict(ctx)
		if err != nil {
			t.Fatalf("ValidateConfigStrict error: %v", err)
		}
		if len(issues) > 0 {
			t.Fatalf("ValidateConfigStrict issues = %v, want none", issues)
		}
	})
}

func TestBuildConfigWorkbenchProjectsHostPackagesAndHostToolchains(t *testing.T) {
	hostCompatTC := registerTargetDefaultsToolchain(t, "t19-wb-host", "", "")
	crossTC := registerTargetDefaultsToolchain(t, "t19-wb-cross", "none", "arm-none-eabi")

	root := t.TempDir()
	r := resolver.NewResolver(nil, root)
	toolNode := localNode("//tool")
	toolNode.Source.Dir = root
	toolNode.Pkg.OnConfig(func(cfg *api.ConfigContext) {
		cfg.SetHostPackage(true)
		cfg.ToolchainOption()
		cfg.Option(api.TargetOSOptionName).SetType(api.OptionString).SetDefault("")
		cfg.Option(api.TargetTripleOptionName).SetType(api.OptionString).SetDefault("")
		cfg.Option("verbose").SetType(api.OptionBool).SetDefault(false)
	})
	appNode := localNode("//app")
	appNode.Source.Dir = root
	appNode.Deps = []string{"//tool"}
	appNode.Pkg.OnConfig(func(cfg *api.ConfigContext) {
		cfg.ToolchainOption()
		cfg.Option("debug").SetType(api.OptionBool).SetDefault(true)
	})

	r.Graph().Packages["//tool"] = toolNode
	r.Graph().Packages["//app"] = appNode
	r.Graph().Order = []string{"//tool", "//app"}
	r.Graph().Roots = []string{"//app"}

	ctx := &RuntimeContext{
		WorkDir:  root,
		Config:   emptyConfig(),
		Resolver: r,
		DepGraph: r.Graph(),
		Paths:    &Paths{ProjectDir: root, DepsDir: filepath.Join(root, ".vmake_deps"), CacheDir: filepath.Join(root, "cache")},
	}
	if err := ApplyConfigured(ctx); err != nil {
		t.Fatalf("Configure: %v", err)
	}

	sess := ctx.Workspace().InteractiveSession()
	if sess == nil {
		t.Fatal("InteractiveSession returned nil")
	}
	cat := sess.Catalog()
	if !cat.HostPackages["//tool"] {
		t.Fatalf("cat.HostPackages[//tool] = %v, want true", cat.HostPackages["//tool"])
	}
	if cat.HostPackages["//app"] {
		t.Fatalf("cat.HostPackages[//app] = true, want false")
	}
	if _, hasOS := cat.Options["//tool"][api.TargetOSOptionName]; hasOS {
		t.Fatalf("host package catalog options should hide %s", api.TargetOSOptionName)
	}
	if _, hasTriple := cat.Options["//tool"][api.TargetTripleOptionName]; hasTriple {
		t.Fatalf("host package catalog options should hide %s", api.TargetTripleOptionName)
	}
	tcOpt := cat.Options["//tool"][api.ToolchainOptionName]
	if tcOpt == nil {
		t.Fatal("host package workbench missing toolchain option")
	}
	var sawHostCompat, sawCross bool
	for _, v := range tcOpt.Values() {
		if v == hostCompatTC {
			sawHostCompat = true
		}
		if v == crossTC {
			sawCross = true
		}
	}
	if !sawHostCompat {
		t.Fatalf("host package toolchain choices %v missing host-compatible %q", tcOpt.Values(), hostCompatTC)
	}
	if sawCross {
		t.Fatalf("host package toolchain choices %v must exclude cross toolchain %q", tcOpt.Values(), crossTC)
	}

	appTCOpt := cat.Options["//app"][api.ToolchainOptionName]
	if appTCOpt == nil {
		t.Fatal("app workbench missing toolchain option")
	}
	var appSawCross bool
	for _, v := range appTCOpt.Values() {
		if v == crossTC {
			appSawCross = true
		}
	}
	if !appSawCross {
		t.Fatalf("ordinary package toolchain choices %v should still include %q", appTCOpt.Values(), crossTC)
	}
}
