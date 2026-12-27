package api

import (
	"reflect"
	"testing"
)

func TestKConfigEntryFluent(t *testing.T) {
	k := (&KConfigEntry{name: "linux"}).
		SetDescription("Linux kernel").
		SetConfigPath(".config").
		SetSrcDir("/src/linux").
		SetMenuconfigCmd("menuconfig").
		AddPreset("defconfig").
		AddPreset("tinyconfig").
		SetDefaultPreset("defconfig").
		SetKConfigPatches(map[string]string{"CONFIG_FOO=n": "CONFIG_FOO=y"})

	spec := BindKConfigSpec(k)
	if spec.Name != "linux" {
		t.Errorf("Name = %q", spec.Name)
	}
	if spec.Description != "Linux kernel" {
		t.Errorf("Description = %q", spec.Description)
	}
	if spec.ConfigPath != ".config" {
		t.Errorf("ConfigPath = %q", spec.ConfigPath)
	}
	if spec.SrcDir != "/src/linux" {
		t.Errorf("SrcDir = %q", spec.SrcDir)
	}
	if spec.MenuconfigCmd != "menuconfig" {
		t.Errorf("MenuconfigCmd = %q", spec.MenuconfigCmd)
	}
	if !reflect.DeepEqual(spec.Presets, []string{"defconfig", "tinyconfig"}) {
		t.Errorf("Presets = %v", spec.Presets)
	}
	if spec.DefaultPreset != "defconfig" {
		t.Errorf("DefaultPreset = %q", spec.DefaultPreset)
	}
	if !reflect.DeepEqual(spec.Patches, map[string]string{"CONFIG_FOO=n": "CONFIG_FOO=y"}) {
		t.Errorf("Patches = %v", spec.Patches)
	}
}

func TestKConfigEntryEmptyDefaults(t *testing.T) {
	spec := BindKConfigSpec(&KConfigEntry{name: "x"})
	if spec.DefaultPreset != "" {
		t.Errorf("DefaultPreset default = %q", spec.DefaultPreset)
	}
	if spec.Presets != nil {
		t.Errorf("Presets default = %v", spec.Presets)
	}
	if spec.Patches != nil {
		t.Errorf("Patches default = %v", spec.Patches)
	}
}

func TestGenRuleBinHeader(t *testing.T) {
	tr := newOwnedTargetRegistry("")
	tgt := tr.Target("t").AddBinHeader("assets/logo.png")
	rules := BindTargetGenRules(tgt)
	if len(rules) != 1 {
		t.Fatalf("got %d rules, want 1", len(rules))
	}
	r := rules[0]
	if r.Kind() != GenRuleBinHeader {
		t.Errorf("Kind = %q", r.Kind())
	}
	if r.Input() != "assets/logo.png" {
		t.Errorf("Input = %q", r.Input())
	}
	if r.OutputStem() != "logo" {
		t.Errorf("OutputStem = %q, want logo", r.OutputStem())
	}
}

func TestTargetInstallDir(t *testing.T) {
	tgt := NewBuildContext("strictpkg", nil).Target("t")
	for _, dir := range []string{"custom/install", "images", ".", ""} {
		if got := tgt.SetInstallDir(dir).InstallDir(); got != dir {
			t.Errorf("InstallDir = %q, want %q", got, dir)
		}
	}
	expectBuildScriptError(t, func() { tgt.SetInstallDir("/custom/install") }, "SetInstallDir")
}

func TestInstallDestinationsRejectInvalidDeclarations(t *testing.T) {
	for _, dest := range []string{
		"../escaped", "../../x", "a/../b", "/abs", "C:", "C:x", `C:\x`, "C:/x", "./C:/x",
		`\\server\share`, "//server/share", `a\..\b`, `share\data`, "bad\x00name", "x\ny", "a\u007fb",
	} {
		t.Run(dest, func(t *testing.T) {
			build := NewBuildContext("strictpkg", nil)
			target := build.Target("app").SetInstallDir("images")
			expectBuildScriptError(t, func() { target.SetInstallDir(dest) }, "SetInstallDir")
			if got := target.InstallDir(); got != "images" {
				t.Errorf("rejected directory changed InstallDir to %q", got)
			}
			build.AddInstalls("data.txt", "share/data.txt")
			expectBuildScriptError(t, func() { build.AddInstalls("bad", dest) }, "AddInstalls")
			if got := BindBuildContextInstallItems(build); len(got) != 1 || got[0].Dest != "share/data.txt" {
				t.Errorf("rejected item changed declarations: %+v", got)
			}
		})
	}
}

func TestTargetSetInstall(t *testing.T) {
	tr := newOwnedTargetRegistry("")
	tgt := tr.Target("t").SetInstall(false)
	if !BindTargetNoInstall(tgt) {
		t.Error("NoInstall should be true after SetInstall(false)")
	}
	tgt.SetInstall(true)
	if BindTargetNoInstall(tgt) {
		t.Error("NoInstall should be false after SetInstall(true)")
	}
}

func TestTargetExcludeLibs(t *testing.T) {
	tr := newOwnedTargetRegistry("")
	tgt := tr.Target("t").
		AddExcludeLibs("libfoo", "libbar")

	if !reflect.DeepEqual(tgt.ExcludeLibs(), []string{"libfoo", "libbar"}) {
		t.Errorf("ExcludeLibs = %v", tgt.ExcludeLibs())
	}
}

func TestTargetSetBuildFunc(t *testing.T) {
	tr := newOwnedTargetRegistry("")
	called := false
	fn := func(act *ActionContext) error {
		called = act != nil && act.PackageName() == "demo"
		return nil
	}
	tgt := tr.Target("t").SetBuildFunc(fn)
	if BindTargetBuildFunc(tgt) == nil {
		t.Fatal("BuildFunc should not be nil after SetBuildFunc")
	}
	act := BindNewActionContextForTarget(BindActionInput{Name: "demo", BuildDir: t.TempDir()})
	if err := BindRunTargetCallback(nil, "", act, BindTargetBuildFunc(tgt)); err != nil || !called {
		t.Fatalf("BindRunTargetCallback: called=%v err=%v", called, err)
	}
}

func TestTargetAddProvidedLibs(t *testing.T) {
	tr := newOwnedTargetRegistry("")
	tgt := tr.Target("t").AddProvidedLibs("libfoo.a", "libbar.a")
	if !reflect.DeepEqual(tgt.ProvidedLibs(), []string{"libfoo.a", "libbar.a"}) {
		t.Errorf("ProvidedLibs = %v", tgt.ProvidedLibs())
	}
}

func TestTargetPublicAttributes(t *testing.T) {
	tr := newOwnedTargetRegistry("")
	tgt := tr.Target("t").
		AddPublicDefines("DEF_A=1", "DEF_B").
		RemovePublicDefines("DEF_B").
		AddPublicCFlags("-Wfoo", "-Wbar").
		RemovePublicCFlags("-Wbar").
		AddPublicCxxFlags("-std=c++20", "-fno-rtti").
		RemovePublicCxxFlags("-fno-rtti").
		AddPublicLdFlags("-Wl,--gc-sections", "-Wl,-s").
		RemovePublicLdFlags("-Wl,-s").
		AddPublicLinks("m", "pthread").
		RemovePublicLinks("pthread")

	if !reflect.DeepEqual(tgt.PublicDefines(), []string{"DEF_A=1"}) {
		t.Errorf("PublicDefines = %v", tgt.PublicDefines())
	}
	if !reflect.DeepEqual(tgt.PublicCFlags(), []string{"-Wfoo"}) {
		t.Errorf("PublicCFlags = %v", tgt.PublicCFlags())
	}
	if !reflect.DeepEqual(tgt.PublicCxxFlags(), []string{"-std=c++20"}) {
		t.Errorf("PublicCxxFlags = %v", tgt.PublicCxxFlags())
	}
	if !reflect.DeepEqual(tgt.PublicLdFlags(), []string{"-Wl,--gc-sections"}) {
		t.Errorf("PublicLdFlags = %v", tgt.PublicLdFlags())
	}
	if !reflect.DeepEqual(tgt.PublicLinks(), []string{"m"}) {
		t.Errorf("PublicLinks = %v", tgt.PublicLinks())
	}

	snap := SnapshotTarget(tgt)
	tgt.AddPublicDefines("MUTATED").AddPublicLinks("dl")
	if !reflect.DeepEqual(snap.PublicDefines(), []string{"DEF_A=1"}) {
		t.Errorf("snap PublicDefines = %v", snap.PublicDefines())
	}
	if !reflect.DeepEqual(snap.PublicLinks(), []string{"m"}) {
		t.Errorf("snap PublicLinks = %v", snap.PublicLinks())
	}
}

func TestTargetUseRequiresAndLinkable(t *testing.T) {
	tr := newOwnedTargetRegistry("")
	tgt := tr.Target("t")
	if BindTargetUsesRequires(tgt) {
		t.Error("UsesRequires should default to false")
	}
	if !tgt.IsLinkable() {
		t.Error("IsLinkable should default to true")
	}
	tgt.UseRequires().SetLinkable(false)
	if !BindTargetUsesRequires(tgt) {
		t.Error("UsesRequires should be true after UseRequires()")
	}
	if tgt.IsLinkable() {
		t.Error("IsLinkable should be false after SetLinkable(false)")
	}
	snap := SnapshotTarget(tgt)
	if !BindTargetUsesRequires(snap) || snap.IsLinkable() {
		t.Error("SnapshotTarget did not preserve UsesRequires or IsLinkable")
	}
}

func TestTargetInputsOutputsAndKeepGlobalSymbols(t *testing.T) {
	tr := newOwnedTargetRegistry("")
	tgt := tr.Target("t").SetKind(TargetVoid).
		AddInputs("a.in", "b.in").
		RemoveInputs("b.in").
		AddOutputs("a.out", "b.out").
		RemoveOutputs("b.out").
		SetKeepGlobalSymbols("keep.syms")

	if !reflect.DeepEqual(tgt.Inputs(), []string{"a.in"}) {
		t.Errorf("Inputs = %v", tgt.Inputs())
	}
	if !reflect.DeepEqual(tgt.Outputs(), []string{"a.out"}) {
		t.Errorf("Outputs = %v", tgt.Outputs())
	}
	if tgt.KeepGlobalSymbols() != "keep.syms" {
		t.Errorf("KeepGlobalSymbols = %q", tgt.KeepGlobalSymbols())
	}
	if !reflect.DeepEqual(BindTargetPostLinkDeps(tgt), []string{"keep.syms"}) {
		t.Errorf("PostLinkDeps = %v", BindTargetPostLinkDeps(tgt))
	}
	steps := BindTargetPostLinkSteps(tgt)
	if len(steps) != 1 || steps[0].Tool != "objcopy" || !reflect.DeepEqual(steps[0].Args, []string{"--keep-global-symbols=keep.syms", "{output}"}) {
		t.Errorf("PostLinkSteps = %+v", steps)
	}
}

func TestTargetAddLinks(t *testing.T) {
	tr := newOwnedTargetRegistry("")
	tgt := tr.Target("t").AddLinks("m", "pthread")
	if !reflect.DeepEqual(tgt.Links(), []string{"m", "pthread"}) {
		t.Errorf("Links = %v", tgt.Links())
	}
}

func TestTargetAddIncludes(t *testing.T) {
	tr := newOwnedTargetRegistry("")
	tgt := tr.Target("t").AddIncludes("include", "/usr/include/foo")
	if !reflect.DeepEqual(tgt.Includes(), []string{"include", "/usr/include/foo"}) {
		t.Errorf("Includes = %v", tgt.Includes())
	}
}

func TestTargetAddDefines(t *testing.T) {
	tr := newOwnedTargetRegistry("")
	tgt := tr.Target("t").AddDefines("FOO=1", "BAR")
	if !reflect.DeepEqual(tgt.Defines(), []string{"FOO=1", "BAR"}) {
		t.Errorf("Defines = %v", tgt.Defines())
	}
}

func TestTargetRemoveCxxFlags(t *testing.T) {
	tr := newOwnedTargetRegistry("")
	tgt := tr.Target("t").AddCxxFlags("-std=c++17", "-O2", "-g")
	tgt.RemoveCxxFlags("-g")
	if !reflect.DeepEqual(tgt.CxxFlags(), []string{"-std=c++17", "-O2"}) {
		t.Errorf("CxxFlags = %v", tgt.CxxFlags())
	}
}

func TestTargetRemoveLdFlags(t *testing.T) {
	tr := newOwnedTargetRegistry("")
	tgt := tr.Target("t").AddLdFlags("-lm", "-lpthread", "-latomic")
	tgt.RemoveLdFlags("-lpthread")
	if !reflect.DeepEqual(tgt.LdFlags(), []string{"-lm", "-latomic"}) {
		t.Errorf("LdFlags = %v", tgt.LdFlags())
	}
}

func TestTargetRemoveIncludesAndPublic(t *testing.T) {
	tr := newOwnedTargetRegistry("")
	tgt := tr.Target("t").
		AddIncludes("a", "b", "c").
		AddPublicIncludes("x", "y", "z")
	tgt.RemoveIncludes("b").RemovePublicIncludes("y")
	if !reflect.DeepEqual(tgt.Includes(), []string{"a", "c"}) {
		t.Errorf("Includes = %v", tgt.Includes())
	}
	if !reflect.DeepEqual(tgt.PublicIncludes(), []string{"x", "z"}) {
		t.Errorf("PublicIncludes = %v", tgt.PublicIncludes())
	}
}

func TestTargetRemoveProvidedLibs(t *testing.T) {
	tr := newOwnedTargetRegistry("")
	tgt := tr.Target("t").AddProvidedLibs("a", "b", "c")
	tgt.RemoveProvidedLibs("b")
	if !reflect.DeepEqual(tgt.ProvidedLibs(), []string{"a", "c"}) {
		t.Errorf("ProvidedLibs = %v", tgt.ProvidedLibs())
	}
}

func TestTargetRegistrySetDefaultFlags(t *testing.T) {
	tr := newOwnedTargetRegistry("")
	tr.SetDefaultFlags(
		[]string{"-DCFLAG"},
		[]string{"-DCXXFLAG"},
		[]string{"-DLDFLAG"},
	)
	tgt := tr.Target("t")
	if !reflect.DeepEqual(tgt.CFlags(), []string{"-DCFLAG"}) {
		t.Errorf("CFlags = %v", tgt.CFlags())
	}
	if !reflect.DeepEqual(tgt.CxxFlags(), []string{"-DCXXFLAG"}) {
		t.Errorf("CxxFlags = %v", tgt.CxxFlags())
	}
	if !reflect.DeepEqual(tgt.LdFlags(), []string{"-DLDFLAG"}) {
		t.Errorf("LdFlags = %v", tgt.LdFlags())
	}
}

func TestTargetLinkerScriptFromTargetOutput(t *testing.T) {
	ctx := NewBuildContext("//app", nil)
	sdk := ctx.Target("sdk").SetKind(TargetStatic).AddNamedOutput("ld", "$builddir/flash.ld")
	ctx.setTargetOutputResolver(func(_ *Target, ref, name string) (string, error) {
		if ref == ":sdk" {
			path, _, err := BindSelectTargetOutput(sdk, name)
			return path, err
		}
		return "", BindNamedOutputNotFoundError(ref, name)
	})
	app := ctx.Target("app").SetKind(TargetBinary)
	app.SetLinkerScript(app.UseTargetOutput(":sdk", "ld"))
	if got := app.LinkerScript(); got != "$builddir/flash.ld" {
		t.Errorf("LinkerScript = %q, want $builddir/flash.ld", got)
	}
	if !BindTargetHasPrivateDep(app, ":sdk") {
		t.Errorf("PrivateDeps = %v, want [:sdk]", app.PrivateDeps())
	}
}

func TestTargetAddPostLinkCustom(t *testing.T) {
	tr := newOwnedTargetRegistry("")
	tgt := tr.Target("t").AddPostLink("custom-tool", "--flag", "{output}")
	steps := BindTargetPostLinkSteps(tgt)
	if len(steps) != 1 {
		t.Fatalf("got %d steps, want 1", len(steps))
	}
	if steps[0].Tool != "custom-tool" {
		t.Errorf("Tool = %q", steps[0].Tool)
	}
	if !reflect.DeepEqual(steps[0].Args, []string{"--flag", "{output}"}) {
		t.Errorf("Args = %v", steps[0].Args)
	}
}

func TestTargetPrebuilt(t *testing.T) {
	tr := newOwnedTargetRegistry("")
	tgt := tr.Target("t").SetPrebuilt("/path/to/prebuilt.so")
	if tgt.Prebuilt() != "/path/to/prebuilt.so" {
		t.Errorf("Prebuilt = %q", tgt.Prebuilt())
	}
}

func TestTargetLinkerScript(t *testing.T) {
	tr := newOwnedTargetRegistry("")
	tgt := tr.Target("t").SetLinkerScript("linker.ld")
	if tgt.LinkerScript() != "linker.ld" {
		t.Errorf("LinkerScript = %q", tgt.LinkerScript())
	}
}

func TestTargetVersionScript(t *testing.T) {
	tr := newOwnedTargetRegistry("")
	tgt := tr.Target("t").SetVersionScript("export.map")
	if tgt.VersionScript() != "export.map" {
		t.Errorf("VersionScript = %q", tgt.VersionScript())
	}
}

func TestTargetSymbolPrefix(t *testing.T) {
	tr := newOwnedTargetRegistry("")
	tgt := tr.Target("t").SetSymbolPrefix("vmake_")
	if tgt.SymbolPrefix() != "vmake_" {
		t.Errorf("SymbolPrefix = %q", tgt.SymbolPrefix())
	}
	steps := BindTargetPostLinkSteps(tgt)
	found := false
	for _, s := range steps {
		if s.Tool == "objcopy" {
			for _, a := range s.Args {
				if a == "--prefix-symbols=vmake_" {
					found = true
				}
			}
		}
	}
	if !found {
		t.Errorf("SetSymbolPrefix should append objcopy step: %+v", steps)
	}
}

func TestBuildContextInstallItems(t *testing.T) {
	ctx := NewBuildContext("pkg", nil)
	ctx.AddInstalls("a", "b").AddInstalls("c", "d")
	items := BindBuildContextInstallItems(ctx)
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2", len(items))
	}
	if items[0].Src != "a" || items[0].Dest != "b" {
		t.Errorf("item 0 = %+v", items[0])
	}

	filter := func(path string, isTargetOutput bool) bool { return true }
	ctx.SetInstallFilter(filter)
	if BindBuildContextInstallFilter(ctx) == nil {
		t.Error("filter should be set")
	}
}

func TestOptionSetInternal(t *testing.T) {
	cfg := NewConfigContext("pkg")
	opt := cfg.Option("pool_size").SetDefault(4096).SetInternal(true)
	if !opt.IsInternal() {
		t.Fatal("expected IsInternal() == true")
	}
	if err := ValidateOption(opt); err != nil {
		t.Fatalf("ValidateOption(internal): %v", err)
	}
	gopt := cfg.GlobalOption("chip").SetInternal(true)
	if err := ValidateOption(gopt); err == nil {
		t.Fatal("expected ValidateOption to reject global + internal option")
	}
}

func TestOptionSetAdvanced(t *testing.T) {
	cfg := NewConfigContext("pkg")
	opt := cfg.Option("cache_size").SetDefault(16).SetAdvanced(true)
	if !opt.IsAdvanced() {
		t.Fatal("expected IsAdvanced() == true")
	}
	if err := ValidateOption(opt); err != nil {
		t.Fatalf("ValidateOption(advanced): %v", err)
	}
	gopt := cfg.GlobalOption("extra_tuning").SetDefault(0).SetAdvanced(true)
	if err := ValidateOption(gopt); err != nil {
		t.Fatalf("ValidateOption(global+advanced): %v", err)
	}
}
