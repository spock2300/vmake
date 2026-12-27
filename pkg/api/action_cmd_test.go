package api

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestConfigContextWhenAndLookupOption(t *testing.T) {
	pkg := BindNewTestPackage("strictpkg", t.TempDir())
	res, err := BindEvalConfig(pkg.OnConfig(func(ctx *ConfigContext) {
		ctx.Option("tls").SetDefault(false)
		ctx.Option("backend").SetValues("mbedtls", "wolfssl").SetDefault("mbedtls")
		if _, ok := ctx.LookupOption("missing"); ok {
			t.Error("LookupOption(missing) = true, want false")
		}
		if opt, ok := ctx.LookupOption("tls"); !ok || opt.Name() != "tls" {
			t.Errorf("LookupOption(tls) = (%v, %v), want tls", opt, ok)
		}

		ctx.AddGlobalCFlags("-DFIRST")
		ctx.When(Enabled("tls"), func(ctx *ConfigContext) {
			ctx.AddGlobalCFlags("-DTLS_ON")
			ctx.SetDefaultVisibilityHidden()
			ctx.When(Eq("backend", "wolfssl"), func(ctx *ConfigContext) {
				ctx.AddGlobalCFlags("-DWOLFSSL")
				ctx.RejectIf(Enabled("tls"), "wolfssl blocked")
				ctx.RequireUnit("crypto_unit")
			})
		})
		ctx.AddGlobalCFlags("-DLAST")
	}), "strictpkg", pkg.RecipeDir())
	if err != nil {
		t.Fatalf("BindEvalConfig: %v", err)
	}
	if res.DefaultVisibilityHidden {
		t.Error("conditional SetDefaultVisibilityHidden leaked unconditionally")
	}

	flagsOff, err := BindEvalGlobalFlagRules(res.FlagRules, map[string]any{"tls": false, "backend": "wolfssl"}, res.Options)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"-DFIRST", "-DLAST"}; !reflect.DeepEqual(flagsOff.CFlags, want) {
		t.Errorf("flagsOff = %v, want %v", flagsOff.CFlags, want)
	}
	hidOff, err := BindEvalVisibilityRules(res.VisibilityRules, map[string]any{"tls": false}, res.Options)
	if err != nil || hidOff {
		t.Errorf("hidOff = (%v, %v), want (false, nil)", hidOff, err)
	}

	flagsOn, err := BindEvalGlobalFlagRules(res.FlagRules, map[string]any{"tls": true, "backend": "wolfssl"}, res.Options)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"-DFIRST", "-DTLS_ON", "-DWOLFSSL", "-DLAST"}; !reflect.DeepEqual(flagsOn.CFlags, want) {
		t.Errorf("flagsOn = %v, want %v", flagsOn.CFlags, want)
	}
	hidOn, err := BindEvalVisibilityRules(res.VisibilityRules, map[string]any{"tls": true}, res.Options)
	if err != nil || !hidOn {
		t.Errorf("hidOn = (%v, %v), want (true, nil)", hidOn, err)
	}

	if len(res.RejectRules) != 1 {
		t.Fatalf("RejectRules = %d, want 1", len(res.RejectRules))
	}
	if len(res.UnitRequires) != 1 || !reflect.DeepEqual(res.UnitRequires[0].Units, []string{"crypto_unit"}) {
		t.Fatalf("UnitRequires = %+v", res.UnitRequires)
	}

	ctx := NewConfigContextWithPackage("strictpkg", pkg)
	ctx.Option("a").SetDefault(true)
	expectBuildScriptError(t, func() {
		ctx.When(Enabled("a"), func(ctx *ConfigContext) {
			ctx.Option("nested")
		})
	}, "Option")
	expectBuildScriptError(t, func() {
		ctx.When(Condition{}, func(ctx *ConfigContext) {})
	}, "When")
}

func TestConfigAccessorMatches(t *testing.T) {
	a := newStrictAccessor()
	declareOptionInMap(a.owner, a.options, "tls").SetDefault(false)
	declareOptionInMap(a.owner, a.options, "mode").SetValues("fast", "small").SetDefault("fast")
	a.cfgVals["tls"] = true
	a.cfgVals["mode"] = "small"

	if !a.Matches(All(Enabled("tls"), Eq("mode", "small"))) {
		t.Error("Matches = false, want true")
	}
	if a.Matches(Eq("mode", "fast")) {
		t.Error("Matches = true, want false")
	}
	expectBuildScriptError(t, func() { a.Matches(Condition{}) }, "Matches")
	expectBuildScriptError(t, func() { a.Matches(Enabled("unknown_opt")) }, "Matches")
}

func TestActionContextAndCmd(t *testing.T) {
	recipeDir := t.TempDir()
	srcDir := t.TempDir()
	buildDir := t.TempDir()
	subDir := filepath.Join(buildDir, "sub")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatal(err)
	}

	pkg := BindNewTestPackage("strictpkg", recipeDir)
	tc := &toolchain.Toolchain{
		Name:   "host",
		Prefix: "arm-none-eabi-",
		Tools:  toolchain.Tools{CC: "sh"},
	}
	cfgCtx := NewConfigContext("strictpkg")
	cfgCtx.Option("flag").SetDefault(false)
	bctx := NewBuildContext("strictpkg", map[string]any{"flag": true})
	bctx.setPackage(pkg)
	BindSetBuildContextOptions(bctx, BindConfigOptions(cfgCtx))
	state, err := (BindPhaseFacts{
		Phase:     BindPhaseBuild,
		Name:      "strictpkg",
		Package:   pkg,
		Dirs:      PkgDirs{RecipeDir: recipeDir, BuildDir: buildDir},
		SourceDir: srcDir,
		Toolchain: tc,
		Platform:  Platform{OS: runtime.GOOS},
	}).stateFor(BindPhaseBuild)
	if err != nil {
		t.Fatal(err)
	}
	bctx.env.BindPhaseState = state

	act := BindNewActionContext(bctx, srcDir, buildDir)
	if got := act.ToolchainName(); got != "host" {
		t.Errorf("ToolchainName = %q, want host", got)
	}
	if got := act.ToolPrefix(); got != "arm-none-eabi-" {
		t.Errorf("ToolPrefix = %q, want arm-none-eabi-", got)
	}
	if got := act.RecipePath("a", "b"); got != filepath.Join(recipeDir, "a", "b") {
		t.Errorf("RecipePath = %q", got)
	}
	if got := act.SourcePath("c.c"); got != filepath.Join(srcDir, "c.c") {
		t.Errorf("SourcePath = %q", got)
	}
	if got := act.BuildPath("out.bin"); got != filepath.Join(buildDir, "out.bin") {
		t.Errorf("BuildPath = %q", got)
	}
	if !act.Matches(Enabled("flag")) {
		t.Error("act.Matches(flag) = false, want true")
	}

	out := act.Cmd("sh", "-c", "printf '%s:%s' \"$CUSTOM_VAR\" \"$(pwd)\"").
		Dir(subDir).
		Env(map[string]string{"CUSTOM_VAR": "ok"}).
		Output()
	if !strings.HasPrefix(out, "ok:") || !strings.HasSuffix(out, filepath.Base(subDir)) {
		t.Errorf("Cmd.Output = %q", out)
	}

	if err := act.Cmd("sh", "-c", "exit 7").TryRun(); err == nil {
		t.Error("TryRun expected non-nil error")
	}
	if _, err := act.Cmd("sh", "-c", "exit 9").TryOutput(); err == nil {
		t.Error("TryOutput expected non-nil error")
	}
	expectBuildScriptError(t, func() { act.Cmd("sh", "-c", "true").Dir(" ") }, "Dir")
	expectBuildScriptError(t, func() { act.Cmd("sh", "-c", "exit 3").Run() }, "Run")
	expectBuildScriptError(t, func() { act.Cmd("sh", "-c", "exit 4").Output() }, "Output")
}

func TestAddPublicIncludeFilesAndTargetVoidSkip(t *testing.T) {
	dir := t.TempDir()
	pkg := BindNewTestPackage("strictpkg", dir)
	pkg.OnBuild(func(ctx *BuildContext) {
		ctx.Target("lib").SetKind(TargetStatic).
			AddPublicIncludeFiles("include", "*.h", "detail/*.hpp")
		ctx.Target("void_test").SetKind(TargetVoid).
			SetTest(true).
			SetSkip("hardware board not attached")
	})
	res, err := BindEvalBuild(BindBuildInput{
		Facts: BindPhaseFacts{
			Phase:     BindPhaseBuild,
			Name:      "strictpkg",
			Package:   pkg,
			Dirs:      PkgDirs{RecipeDir: dir, BuildDir: filepath.Join(dir, "build")},
			Toolchain: &toolchain.Toolchain{Name: "host"},
			Platform:  Platform{OS: runtime.GOOS},
		},
	})
	if err != nil {
		t.Fatalf("BindEvalBuild: %v", err)
	}
	lib := res.Targets["lib"]
	if want := []string{"*.h", "detail/*.hpp"}; !reflect.DeepEqual(BindTargetIncludeRule(lib, "include"), want) {
		t.Errorf("IncludeRule = %v, want %v", BindTargetIncludeRule(lib, "include"), want)
	}
	if got := BindTargetSkipReason(res.Targets["void_test"]); got != "hardware board not attached" {
		t.Errorf("SkipReason = %q", got)
	}
	libMut := newOwnedTargetRegistry("").Target("lib").SetKind(TargetStatic).
		AddPublicIncludeFiles("include", "*.h").
		RemovePublicIncludes("./include/")
	if got := BindTargetIncludeRule(libMut, "include"); len(got) != 0 {
		t.Errorf("RemovePublicIncludes normalized rule = %v, want empty", got)
	}
}

func TestV2ReviewRegressionFixes(t *testing.T) {
	t.Run("zero-value Cmd Dir and Env fail with read-only error instead of nil panic", func(t *testing.T) {
		var zero Cmd
		expectBuildScriptError(t, func() { RunScriptSafe("strictpkg", func() { zero.Dir("/tmp") }) }, "Dir")
		expectBuildScriptError(t, func() { RunScriptSafe("strictpkg", func() { zero.Env(map[string]string{"A": "1"}) }) }, "Env")
	})

	t.Run("cross-package Matches works on configReader while package-local condition sites reject colons", func(t *testing.T) {
		pkg := BindNewTestPackage("strictpkg", t.TempDir())
		cfg := NewConfigContextWithPackage("strictpkg", pkg)
		opt := cfg.Option("local").SetDefault(false)
		expectBuildScriptError(t, func() { cfg.When(Enabled("//dep:tls"), func(*ConfigContext) {}) }, "When")
		expectBuildScriptError(t, func() { cfg.RejectIf(Enabled("//dep:tls"), "bad") }, "RejectIf")
		expectBuildScriptError(t, func() { RunScriptSafe("strictpkg", func() { opt.SetShowIf(Enabled("//dep:tls")) }) }, "SetShowIf")
		expectBuildScriptError(t, func() { pkg.AddRequiresIf(Enabled("//dep:tls"), "//other") }, "AddRequiresIf")
		expectBuildScriptError(t, func() { pkg.AddSourceRequiresIf(Enabled("//dep:tls"), "//other") }, "AddSourceRequiresIf")

		depOpt := NewConfigContext("//dep").Option("mode").SetValues("off", "fast").SetDefault("off")
		bctx := NewBuildContext("strictpkg", map[string]any{"local": true})
		BindSetBuildContextOptions(bctx, BindConfigOptions(cfg))
		bctx.setConfigLookup(func(p, name string) (any, *Option, error) {
			if p == "//dep" && name == "mode" {
				return "fast", depOpt, nil
			}
			return nil, nil, nil
		})
		if !bctx.Matches(All(Enabled("local"), Eq("//dep:mode", "fast"))) {
			t.Fatal("cross-package Matches = false, want true")
		}
		expectBuildScriptError(t, func() { bctx.Matches(Eq("//dep:mode", "invalid_choice")) }, "Matches")
	})

	t.Run("BindEvalConfigureDeps live overlay validates OptionExists and ValidateOptionValue and supports Matches", func(t *testing.T) {
		depOpt := NewConfigContext("//dep").Option("mode").SetValues("off", "fast").SetDefault("off")
		pkg := BindNewTestPackage("//app", t.TempDir())
		pkg.OnConfigureDeps(func(ctx *DepConfigContext) {
			ctx.SetDefault("//dep", "mode", "fast")
			if !ctx.Matches(Eq("//dep:mode", "fast")) {
				t.Error("Matches(//dep:mode == fast) = false after SetDefault")
			}
			ctx.SetDefault("//nondep", "mode", "fast")
			if got := ctx.String("//nondep:mode"); got != "off" {
				t.Errorf("non-dep SetDefault leaked into live overlay: got %q, want off", got)
			}
			ctx.SetDefault("//dep", "mode", "bogus_choice")
			_ = ctx.String("//dep:mode")
		})
		_, err := BindEvalConfigureDeps(BindConfigureDepsInput{
			Facts: BindPhaseFacts{Phase: BindPhaseConfigureDeps, Name: "//app", Package: pkg},
			Lookup: func(p, name string) (any, *Option, error) {
				return "off", depOpt, nil
			},
			OptionExists: func(depPkg, option string) (bool, error) {
				return depPkg == "//dep" && option == "mode", nil
			},
			OptionExplicit: func(depPkg, option string) (bool, error) {
				return false, nil
			},
		})
		if err == nil || !strings.Contains(err.Error(), "bogus_choice") {
			t.Fatalf("expected live overlay validation error for bogus_choice, got %v", err)
		}
	})

	t.Run("TargetVoid post-link outputs and LookupDepSourceDir", func(t *testing.T) {
		dir := t.TempDir()
		voidT := newOwnedTargetRegistry("").Target("fw").SetKind(TargetVoid).AddOutputs("fw.elf", "{output}.bin")
		if !reflect.DeepEqual(voidT.Outputs(), []string{"fw.elf", "{output}.bin"}) {
			t.Fatalf("TargetVoid Outputs() = %v, want [fw.elf {output}.bin]", voidT.Outputs())
		}
		if !reflect.DeepEqual(BindTargetVoidOutputs(voidT), []string{"fw.elf"}) {
			t.Fatalf("BindTargetVoidOutputs(TargetVoid) = %v, want [fw.elf]", BindTargetVoidOutputs(voidT))
		}
		if !reflect.DeepEqual(BindTargetPostLinkOutputs(voidT), []string{"{output}.bin"}) {
			t.Fatalf("BindTargetPostLinkOutputs(TargetVoid) = %v, want [{output}.bin]", BindTargetPostLinkOutputs(voidT))
		}

		goodPkg := BindNewTestPackage("strictpkg", dir)
		goodPkg.OnBuild(func(ctx *BuildContext) {
			if d, ok := ctx.LookupDepSourceDir("//declared"); !ok || d != "/src/declared" {
				t.Errorf("LookupDepSourceDir(//declared) = (%q, %v)", d, ok)
			}
			if d, ok := ctx.LookupDepSourceDir("//undeclared"); ok || d != "" {
				t.Errorf("LookupDepSourceDir(//undeclared) = (%q, %v), want (\"\", false)", d, ok)
			}
			expectBuildScriptError(t, func() { ctx.LookupDepSourceDir(" ") }, "LookupDepSourceDir")
		})
		_, err := BindEvalBuild(BindBuildInput{
			Facts: BindPhaseFacts{
				Phase:     BindPhaseBuild,
				Name:      "strictpkg",
				Package:   goodPkg,
				Dirs:      PkgDirs{RecipeDir: dir, BuildDir: filepath.Join(dir, "build")},
				Toolchain: &toolchain.Toolchain{Name: "host"},
				Platform:  Platform{OS: runtime.GOOS},
			},
			Callbacks: BindBuildCallbacks{
				LookupDepSourceDir: func(depRef string) (string, bool) {
					if depRef == "//declared" {
						return "/src/declared", true
					}
					return "", false
				},
			},
		})
		if err != nil {
			t.Fatalf("BindEvalBuild LookupDepSourceDir: %v", err)
		}
	})
}
