package api

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
)

func TestBuildContextConfigPropagationFlags(t *testing.T) {
	ctx := NewBuildContext("app", nil)

	ctx.GenerateConfigHeader("foo", "", "bar")
	if !BindBuildContextGenConfigHeader(ctx) {
		t.Error("GenConfigHeader should be true")
	}
	if !reflect.DeepEqual(BindBuildContextImportConfigs(ctx), []string{"foo", "bar"}) {
		t.Errorf("ImportConfigs = %v, want [foo bar]", BindBuildContextImportConfigs(ctx))
	}

	ctx.GenerateConfigDefines()
	if !BindBuildContextGenConfigDefines(ctx) {
		t.Error("GenConfigDefines should be true")
	}
}

func TestBuildContextGenerateConfigImportsAppend(t *testing.T) {
	ctx := NewBuildContext("app", nil)
	ctx.GenerateConfigHeader("a").GenerateConfigDefines("b", "c")
	if !BindBuildContextGenConfigHeader(ctx) || !BindBuildContextGenConfigDefines(ctx) {
		t.Error("expected both GenConfigHeader and GenConfigDefines enabled")
	}
	if !reflect.DeepEqual(BindBuildContextImportConfigs(ctx), []string{"a", "b", "c"}) {
		t.Errorf("ImportConfigs not appending: %v", BindBuildContextImportConfigs(ctx))
	}
}

func TestBuildContextDepSourceDir(t *testing.T) {
	ctx := NewBuildContext("strictpkg", nil)
	expectBuildScriptError(t, func() { ctx.DepSourceDir("//dep") }, "DepSourceDir")

	ctx.depSourceDirFunc = func(ref string) string { return "/src/" + ref }
	if got := ctx.DepSourceDir("official/zlib"); got != "/src/official/zlib" {
		t.Errorf("DepSourceDir = %q, want /src/official/zlib", got)
	}
}

func TestTargetUseTargetOutput(t *testing.T) {
	if BindTargetOutputTokenPrefix() != "$target_output(" {
		t.Fatalf("target output token prefix = %q, want $target_output(", BindTargetOutputTokenPrefix())
	}

	ctx := NewBuildContext("//app", nil)
	ctx.setTargetOutputResolver(func(_ *Target, ref, name string) (string, error) {
		if name != "" {
			return "/abs/out/" + ref + "#" + name, nil
		}
		return "/abs/out/" + ref, nil
	})

	pack := ctx.Target("pack").SetKind(TargetVoid)
	got1 := pack.UseTargetOutput(":app")
	got1Bin := pack.UseTargetOutput(":app", "bin")
	got2 := pack.UseTargetOutput("//lib:foo", "bin")

	if got1 != "/abs/out/:app" {
		t.Errorf("UseTargetOutput(:app) = %q", got1)
	}
	if got1Bin != "/abs/out/:app#bin" {
		t.Errorf("UseTargetOutput(:app, bin) = %q", got1Bin)
	}
	if got2 != "/abs/out///lib:foo#bin" {
		t.Errorf("UseTargetOutput(//lib:foo, bin) = %q", got2)
	}
	if len(pack.Deps()) != 0 {
		t.Errorf("Deps = %v, want empty (UseTargetOutput records private deps)", pack.Deps())
	}
	if !reflect.DeepEqual(pack.PrivateDeps(), []string{":app", "//lib:foo"}) {
		t.Errorf("PrivateDeps = %v, want [:app //lib:foo]", pack.PrivateDeps())
	}
	if !reflect.DeepEqual(pack.Inputs(), []string{"/abs/out/:app", "/abs/out/:app#bin", "/abs/out///lib:foo#bin"}) {
		t.Errorf("Inputs = %v", pack.Inputs())
	}
}

func TestTargetUseTargetOutputTooManyNamesPanics(t *testing.T) {
	defer func() {
		r := recover()
		if _, ok := r.(*BuildScriptError); !ok {
			t.Fatalf("expected *BuildScriptError, got %T (%v)", r, r)
		}
	}()
	ctx := NewBuildContext("//app", nil)
	ctx.setTargetOutputResolver(func(_ *Target, ref, name string) (string, error) { return "/x", nil })
	ctx.Target("pack").UseTargetOutput(":app", "a", "b")
	t.Fatal("expected *BuildScriptError")
}

func TestTargetUseTargetOutputWithoutResolverPanics(t *testing.T) {
	defer func() {
		r := recover()
		if _, ok := r.(*BuildScriptError); !ok {
			t.Fatalf("expected *BuildScriptError, got %T (%v)", r, r)
		}
	}()
	tgt := newOwnedTargetRegistry("").Target("pack")
	tgt.UseTargetOutput(":app")
	t.Fatal("expected *BuildScriptError")
}

func TestConfigContextGlobalFlagsBuffered(t *testing.T) {
	var collected, collectedCxx []string
	ctx := NewConfigContext("app")
	ctx.setGlobalCFlagsFunc(func(flags ...string) {
		collected = append(collected, flags...)
	})
	ctx.setGlobalCxxFlagsFunc(func(flags ...string) {
		collectedCxx = append(collectedCxx, flags...)
	})

	ctx.AddGlobalCFlags("-a", "-b")
	ctx.AddGlobalDefines("FOO=1", "-DBAR")
	if !reflect.DeepEqual(collected, []string{"-a", "-b", "-DFOO=1", "-DBAR"}) {
		t.Errorf("collected C = %v", collected)
	}
	if !reflect.DeepEqual(collectedCxx, []string{"-DFOO=1", "-DBAR"}) {
		t.Errorf("collected CXX = %v", collectedCxx)
	}
}

func TestConfigContextSetDefaultVisibilityHidden(t *testing.T) {
	var cflags, cxxflags []string
	pkg := NewPackage()
	dep := NewPackage()
	ctx := NewConfigContextWithPackage("app", pkg)
	depCtx := NewConfigContextWithPackage("dep", dep)
	ctx.setGlobalCFlagsFunc(func(f ...string) { cflags = append(cflags, f...) })
	ctx.setGlobalCxxFlagsFunc(func(f ...string) { cxxflags = append(cxxflags, f...) })

	if ctx.SetDefaultVisibilityHidden().SetDefaultVisibilityHidden() != ctx {
		t.Fatal("visibility setter did not return the context")
	}
	if !ctx.defaultVisibilityHidden || depCtx.defaultVisibilityHidden {
		t.Fatal("visibility must be enabled only on the declaring package")
	}
	if len(cflags) != 0 || len(cxxflags) != 0 {
		t.Fatalf("package visibility leaked into global flags: C=%v CXX=%v", cflags, cxxflags)
	}
	c, cxx := BindVisibilityFlags(ctx.defaultVisibilityHidden)
	if !reflect.DeepEqual(c, []string{"-fvisibility=hidden"}) {
		t.Errorf("cflags = %v", c)
	}
	want := []string{"-fvisibility=hidden", "-fvisibility-inlines-hidden"}
	if !reflect.DeepEqual(cxx, want) {
		t.Errorf("cxxflags = %v, want %v", cxx, want)
	}
	if c, cxx := BindVisibilityFlags(depCtx.defaultVisibilityHidden); len(c) != 0 || len(cxx) != 0 {
		t.Fatalf("undeclared dependency has visibility flags: %v %v", c, cxx)
	}
	c[0] = "changed"
	cxx[0] = "changed"
	c, cxx = BindVisibilityFlags(ctx.defaultVisibilityHidden)
	if c[0] != "-fvisibility=hidden" || cxx[0] != "-fvisibility=hidden" {
		t.Fatal("visibility getter exposes mutable package state")
	}
}

func TestConfigContextVisibilityWithoutPackageReportsScriptError(t *testing.T) {
	defer func() {
		err, ok := recover().(*BuildScriptError)
		if !ok || err.Package != "app" || err.Op != "SetDefaultVisibilityHidden" {
			t.Fatalf("expected package visibility script error, got %v", err)
		}
	}()
	NewConfigContext("app").SetDefaultVisibilityHidden()
	t.Fatal("expected script error")
}

func TestConfigContextKConfigDelegatesToPackage(t *testing.T) {
	pkg := NewPackage()
	ctx := NewConfigContextWithPackage("app", pkg)
	entry := ctx.KConfig("linux")
	if entry == nil {
		t.Fatal("KConfig returned nil")
	}
	if got := BindKConfigSpec(entry).Name; got != "linux" {
		t.Errorf("name = %q", got)
	}
	if len(ctx.kconfigEntries) != 1 {
		t.Errorf("ctx should have 1 kconfig entry, got %d", len(ctx.kconfigEntries))
	}
}

func TestConfigContextGlobalOption(t *testing.T) {
	ctx := NewConfigContext("app")
	opt := ctx.GlobalOption("my-global")
	if opt == nil {
		t.Fatal("GlobalOption returned nil")
	}
	if !opt.IsGlobal() {
		t.Error("option should be marked global")
	}
	if opt.Group() != "" {
		t.Errorf("GlobalOption Group() = %q, want empty", opt.Group())
	}
}

func TestConfigContextToolchainOption(t *testing.T) {
	ctx := NewConfigContext("app")
	opt := ctx.ToolchainOption()
	if opt == nil {
		t.Fatal("ToolchainOption returned nil")
	}
	if opt.Name() != ToolchainOptionName {
		t.Errorf("name = %q", opt.Name())
	}
	if opt.Default() != "host" {
		t.Errorf("default = %v, want host", opt.Default())
	}
}

func TestConfigContextSetHostPackage(t *testing.T) {
	pkg := NewPackage().setName("tool")
	ctx := NewConfigContextWithPackage("tool", pkg)
	if ctx.hostPackage {
		t.Fatal("hostPackage should default to false")
	}
	ctx.SetHostPackage(true)
	if !ctx.hostPackage {
		t.Fatal("hostPackage should be true after SetHostPackage(true)")
	}
	ctx.SetHostPackage(false)
	if ctx.hostPackage {
		t.Fatal("hostPackage should be false after SetHostPackage(false)")
	}
}

func TestConfigContextSetHostPackageAndChipProfileMutuallyExclusive(t *testing.T) {
	t.Run("host then chip", func(t *testing.T) {
		pkg := NewPackage().setName("tool")
		ctx := NewConfigContextWithPackage("tool", pkg)
		ctx.SetHostPackage(true)
		defer func() {
			r := recover()
			bse, ok := r.(*BuildScriptError)
			if !ok {
				t.Fatalf("expected *BuildScriptError, got %T (%v)", r, r)
			}
			if bse.Op != "SetChipProfile" {
				t.Errorf("op = %q, want SetChipProfile", bse.Op)
			}
		}()
		ctx.SetChipProfile(ChipProfile{Name: "stm32"})
		t.Fatal("expected SetChipProfile to panic after SetHostPackage(true)")
	})

	t.Run("chip then host", func(t *testing.T) {
		pkg := NewPackage().setName("chip")
		ctx := NewConfigContextWithPackage("chip", pkg)
		ctx.SetChipProfile(ChipProfile{Name: "stm32"})
		defer func() {
			r := recover()
			bse, ok := r.(*BuildScriptError)
			if !ok {
				t.Fatalf("expected *BuildScriptError, got %T (%v)", r, r)
			}
			if bse.Op != "SetHostPackage" {
				t.Errorf("op = %q, want SetHostPackage", bse.Op)
			}
		}()
		ctx.SetHostPackage(true)
		t.Fatal("expected SetHostPackage(true) to panic after SetChipProfile")
	})
}

func TestConfigContextHostPackageForbidsGlobalOption(t *testing.T) {
	pkg := NewPackage().setName("tool")
	ctx := NewConfigContextWithPackage("tool", pkg)
	ctx.SetHostPackage(true)
	defer func() {
		r := recover()
		bse, ok := r.(*BuildScriptError)
		if !ok {
			t.Fatalf("expected *BuildScriptError, got %T (%v)", r, r)
		}
		if bse.Op != "GlobalOption" {
			t.Errorf("op = %q, want GlobalOption", bse.Op)
		}
	}()
	ctx.GlobalOption("foo")
	t.Fatal("expected GlobalOption to panic on host package")
}

func TestConfigContextGlobalOptionThenHostPackagePanics(t *testing.T) {
	pkg := NewPackage().setName("tool")
	ctx := NewConfigContextWithPackage("tool", pkg)
	ctx.GlobalOption("foo")
	defer func() {
		r := recover()
		bse, ok := r.(*BuildScriptError)
		if !ok {
			t.Fatalf("expected *BuildScriptError, got %T (%v)", r, r)
		}
		if bse.Op != "SetHostPackage" {
			t.Errorf("op = %q, want SetHostPackage", bse.Op)
		}
	}()
	ctx.SetHostPackage(true)
	t.Fatal("expected SetHostPackage(true) to panic after GlobalOption")
}

func TestBuildContextAddInstallsAndFilter(t *testing.T) {
	ctx := NewBuildContext("app", nil)
	ctx.AddInstalls("src/bin", "bin/mybin")
	ctx.SetInstallFilter(func(path string, isTargetOutput bool) bool {
		return isTargetOutput
	})
	items := BindBuildContextInstallItems(ctx)
	if len(items) != 1 {
		t.Fatalf("got %d items, want 1", len(items))
	}
	if items[0].Src != "src/bin" || items[0].Dest != "bin/mybin" {
		t.Errorf("item = %+v", items[0])
	}
	filter := BindBuildContextInstallFilter(ctx)
	if filter == nil || !filter("bin/mybin", true) || filter("share/doc", false) {
		t.Error("SetInstallFilter callback did not round-trip")
	}
}

func TestNewBuildContextDefaults(t *testing.T) {
	ctx := NewBuildContext("app", map[string]any{"k": "v"})
	if ctx.PackageName() != "app" {
		t.Errorf("PackageName = %q", ctx.PackageName())
	}
	if ctx.String("k") != "v" {
		t.Errorf("String(k) = %q", ctx.String("k"))
	}
	if BindBuildContextTargets(ctx) == nil {
		t.Error("BindBuildContextTargets should not be nil")
	}
}

func TestNewCleanContextDefaults(t *testing.T) {
	ctx := NewCleanContext("app", map[string]any{"k": "v"})
	if ctx.PackageName() != "app" {
		t.Errorf("PackageName = %q", ctx.PackageName())
	}
	if ctx.String("k") != "v" {
		t.Errorf("String(k) = %q", ctx.String("k"))
	}
}

func TestHostExeName(t *testing.T) {
	want := TargetFilename(TargetBinary, "mcubootpack", Platform{}.OSOrHost())
	if got := HostExeName("mcubootpack"); got != want {
		t.Errorf("HostExeName = %q, want %q", got, want)
	}
}

func TestUseOptionalTargetOutputWhenPresent(t *testing.T) {
	ctx := NewBuildContext("//firmware", nil)
	ctx.setTargetOutputResolver(func(_ *Target, ref, name string) (string, error) {
		return "/tmp/app/romfs.bin", nil
	})
	fw := ctx.Target("firmware").SetKind(TargetVoid)
	got := fw.UseOptionalTargetOutput("@app://app:app", "romfs")
	if got != "/tmp/app/romfs.bin" {
		t.Fatalf("got %q, want /tmp/app/romfs.bin", got)
	}
	if len(BindTargetUnitDeps(fw)) != 1 {
		t.Fatalf("expected 1 unit dep, got %+v", BindTargetUnitDeps(fw))
	}
	if len(fw.Inputs()) != 1 || fw.Inputs()[0] != "/tmp/app/romfs.bin" {
		t.Fatalf("expected input /tmp/app/romfs.bin, got %v", fw.Inputs())
	}
}

func TestUseOptionalTargetOutputWhenMissingReturnsEmpty(t *testing.T) {
	ctx := NewBuildContext("//firmware", nil)
	ctx.setTargetOutputResolver(func(_ *Target, ref, name string) (string, error) {
		return "", BindNamedOutputNotFoundError("app", "romfs")
	})
	fw := ctx.Target("firmware").SetKind(TargetVoid)
	got := fw.UseOptionalTargetOutput("@app://app:app", "romfs")
	if got != "" {
		t.Fatalf("expected empty string, got %q", got)
	}
	if len(BindTargetUnitDeps(fw)) != 0 {
		t.Fatalf("expected no unit dep when optional output missing, got %+v", BindTargetUnitDeps(fw))
	}
	if len(fw.Inputs()) != 0 {
		t.Fatalf("expected no inputs when optional output missing, got %v", fw.Inputs())
	}
}

func TestOptionalOutputDoesNotHideDeclarationErrors(t *testing.T) {
	for _, cause := range []error{BindNamedOutputNotFoundError("app", ""), fmt.Errorf("declare producer: %w", BindNamedOutputNotFoundError("other", "unknown")), errors.New("named output not found")} {
		t.Run(cause.Error(), func(t *testing.T) {
			ctx := NewBuildContext("//firmware", nil)
			ctx.setTargetOutputResolver(func(*Target, string, string) (string, error) { return "", cause })
			defer func() {
				if _, ok := recover().(*BuildScriptError); !ok {
					t.Fatalf("suppressed %v", cause)
				}
			}()
			ctx.Target("fw").UseOptionalTargetOutput("@app://app:app", "romfs")
		})
	}
}

func TestUseOptionalTargetOutputNonMissingErrorsStillFail(t *testing.T) {
	ctx := NewBuildContext("//firmware", nil)
	ctx.setTargetOutputResolver(func(_ *Target, ref, name string) (string, error) {
		return "", errors.New("unknown build unit \"missing\"")
	})
	fw := ctx.Target("firmware").SetKind(TargetVoid)
	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("expected panic on non-missing error")
		}
		if _, ok := r.(*BuildScriptError); !ok {
			t.Fatalf("expected *BuildScriptError, got %T: %v", r, r)
		}
	}()
	fw.UseOptionalTargetOutput("@missing://app:app", "romfs")
}

func TestTargetSetMetaTypesAndClone(t *testing.T) {
	ctx := NewBuildContext("//app", nil)
	tgt := ctx.Target("app").SetKind(TargetVoid).
		SetMeta("diagnostics", true).
		SetMeta("board", "k137").
		SetMeta("slot", 2)
	meta := tgt.Meta()
	if meta["diagnostics"] != true || meta["board"] != "k137" || meta["slot"] != 2 {
		t.Fatalf("unexpected meta: %+v", meta)
	}
	meta["diagnostics"] = false
	if tgt.Meta()["diagnostics"] != true {
		t.Fatalf("Meta() must return a read-only clone")
	}
	snap := SnapshotTarget(tgt)
	if snap.Meta()["board"] != "k137" || snap.Meta()["slot"] != 2 {
		t.Fatalf("SnapshotTarget did not preserve meta: %+v", snap.Meta())
	}
}

func TestTargetSetMetaRejectsUnsupportedType(t *testing.T) {
	ctx := NewBuildContext("//app", nil)
	tgt := ctx.Target("app").SetKind(TargetVoid)
	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("expected panic")
		}
		if _, ok := r.(*BuildScriptError); !ok {
			t.Fatalf("expected *BuildScriptError, got %T: %v", r, r)
		}
	}()
	tgt.SetMeta("bad", 1.5)
}

func TestBuildContextTargetMetaQueries(t *testing.T) {
	ctx := NewBuildContext("//firmware", nil)
	ctx.setTargetMetaResolver(func(ref, key string) (any, bool, error) {
		switch key {
		case "diagnostics":
			return true, true, nil
		case "board":
			return "k137", true, nil
		case "slot":
			return 2, true, nil
		default:
			return nil, false, nil
		}
	})
	if v, ok := ctx.TargetMeta("@app://app:app", "diagnostics"); !ok || v != true {
		t.Fatalf("expected (true, true), got (%v, %v)", v, ok)
	}
	if v, ok := ctx.TargetMeta("@app://app:app", "board"); !ok || v != "k137" {
		t.Fatalf("expected (k137, true), got (%v, %v)", v, ok)
	}
	if v, ok := ctx.TargetMeta("@app://app:app", "slot"); !ok || v != 2 {
		t.Fatalf("expected (2, true), got (%v, %v)", v, ok)
	}
	if v, ok := ctx.TargetMeta("@app://app:app", "unset"); ok || v != nil {
		t.Fatalf("expected (nil, false), got (%v, %v)", v, ok)
	}
}
