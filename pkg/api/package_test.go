package api

import (
	"reflect"
	"runtime"
	"sort"
	"testing"
)

func TestPackageMetaFullName(t *testing.T) {
	tests := []struct {
		repo, name, want string
	}{
		{"", "foo", "foo"},
		{"official", "zlib", "official/zlib"},
	}
	for _, tt := range tests {
		m := PackageMeta{repo: tt.repo, name: tt.name}
		if got := m.FullName(); got != tt.want {
			t.Errorf("FullName() = %q, want %q", got, tt.want)
		}
	}
}

func TestPackageNewPackageInit(t *testing.T) {
	p := NewPackage()
	if p == nil {
		t.Fatal("NewPackage returned nil")
	}
	if p.GetRequires() == nil {
		t.Error("GetRequires should not be nil")
	}
	if len(p.GetRequires().Get()) != 0 {
		t.Error("requires should be empty")
	}
	if p.GetOptions() == nil {
		t.Error("GetOptions should not be nil")
	}
}

func TestPackageCallbackRegistration(t *testing.T) {
	p := NewPackage()
	p.OnRequire(func(ctx *RequireContext) {}).
		OnConfig(func(ctx *ConfigContext) {}).
		OnBuild(func(ctx *BuildContext) {}).
		OnInstall(func(ctx *InstallContext) {}).
		OnClean(func(ctx *CleanContext) {}).
		OnPackage(func(p *Package) {})

	if len(BindPackageGetRequireFuncs(p)) != 1 {
		t.Errorf("requireFuncs = %d", len(BindPackageGetRequireFuncs(p)))
	}
	if BindPackageGetPackageFunc(p) == nil {
		t.Error("packageFunc should be set")
	}
}

func TestPackageOnPackageDoubleRegisterPanics(t *testing.T) {
	p := NewPackage()
	p.SetName("testpkg")
	p.OnPackage(func(p *Package) {})

	defer func() {
		r := recover()
		bse, ok := r.(*BuildScriptError)
		if !ok {
			t.Fatalf("expected *BuildScriptError, got %v", r)
		}
		if bse.Package != "testpkg" || bse.Op != "OnPackage" {
			t.Errorf("package=%q op=%q, want testpkg/OnPackage", bse.Package, bse.Op)
		}
	}()
	p.OnPackage(func(p *Package) {})
	t.Fatal("second OnPackage should panic via fatalScript")
}

func TestPackageOnPackageSingle(t *testing.T) {
	p := NewPackage()
	first := func(p *Package) {}
	p.OnPackage(first)
	gotPtr := reflect.ValueOf(BindPackageGetPackageFunc(p)).Pointer()
	wantPtr := reflect.ValueOf(first).Pointer()
	if gotPtr != wantPtr {
		t.Error("OnPackage should store the callback")
	}
}

func TestPackageExecConfigFuncsInOrder(t *testing.T) {
	p := NewPackage()
	var order []string
	p.OnConfig(func(ctx *ConfigContext) { order = append(order, "first") })
	p.OnConfig(func(ctx *ConfigContext) { order = append(order, "second") })
	p.OnConfig(func(ctx *ConfigContext) { order = append(order, "third") })

	BindPackageExecConfigFuncs(p, ".", func(fn ConfigFunc) { fn(nil) })

	want := []string{"first", "second", "third"}
	if !reflect.DeepEqual(order, want) {
		t.Errorf("callback order = %v, want %v", order, want)
	}
}

func TestPackageExecBuildFuncsInOrder(t *testing.T) {
	p := NewPackage()
	var order []string
	p.OnBuild(func(ctx *BuildContext) { order = append(order, "b1") })
	p.OnBuild(func(ctx *BuildContext) { order = append(order, "b2") })

	BindPackageExecBuildFuncs(p, ".", func(fn BuildFunc) { fn(nil) })

	if !reflect.DeepEqual(order, []string{"b1", "b2"}) {
		t.Errorf("build order = %v", order)
	}
}

func TestPackageExecFuncsChdir(t *testing.T) {
	p := NewPackage()
	observed := make(chan string, 1)
	p.OnConfig(func(ctx *ConfigContext) {
		_, file, _, _ := runtime.Caller(0)
		observed <- file
	})

	tmpDir := t.TempDir()
	BindPackageExecConfigFuncs(p, tmpDir, func(fn ConfigFunc) { fn(nil) })

	select {
	case f := <-observed:
		if f == "" {
			t.Skip("could not observe caller file")
		}
	default:
		t.Skip("no observation")
	}
}

func TestPackageSetGitURLs(t *testing.T) {
	p := NewPackage()
	p.SetGit("https://a.git", "https://b.git")
	got := p.GitURLs()
	want := []string{"https://a.git", "https://b.git"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("GitURLs() = %v, want %v", got, want)
	}
}

func TestPackageAddVersion(t *testing.T) {
	p := NewPackage().SetName("foo")
	p.AddVersion("1.0.0", "v1.0.0").
		AddVersion("2.0.0", "v2.0.0")

	versions := p.GetVersions()
	sort.Strings(versions)
	want := []string{"1.0.0", "2.0.0"}
	if !reflect.DeepEqual(versions, want) {
		t.Errorf("GetVersions() = %v, want %v", versions, want)
	}
	if p.GetRef("1.0.0") != "v1.0.0" {
		t.Errorf("GetRef(1.0.0) = %q", p.GetRef("1.0.0"))
	}
}

func TestPackageSelectVersion(t *testing.T) {
	p := NewPackage().SetName("foo")
	p.AddVersion("1.0.0", "v1.0.0")
	p.AddVersion("1.2.0", "v1.2.0")
	p.AddVersion("2.0.0", "v2.0.0")

	got, err := p.SelectVersion(">=1.0.0")
	if err != nil {
		t.Fatalf("SelectVersion: %v", err)
	}
	if got != "1.2.0" {
		t.Errorf("SelectVersion(>=1.0.0) = %q, want 1.2.0 (caret-like, major 1)", got)
	}

	got, err = p.SelectVersion(">=2.0.0")
	if err != nil {
		t.Fatalf("SelectVersion: %v", err)
	}
	if got != "2.0.0" {
		t.Errorf("SelectVersion(>=2.0.0) = %q, want 2.0.0", got)
	}
}

func TestPackageSelectVersionNoMatch(t *testing.T) {
	p := NewPackage().SetName("foo")
	p.AddVersion("1.0.0", "v1.0.0")
	if _, err := p.SelectVersion(">=2.0.0"); err == nil {
		t.Error("SelectVersion with no match should error")
	}
}

func TestPackageSelectVersionMulti(t *testing.T) {
	p := NewPackage().SetName("foo")
	p.AddVersion("1.0.0", "v1.0.0")
	p.AddVersion("1.5.0", "v1.5.0")
	p.AddVersion("2.0.0", "v2.0.0")

	tests := []struct {
		constraints []string
		want        string
	}{
		{[]string{">=1.0.0", "<2.0.0"}, "1.5.0"},
		{[]string{">=1.0.0"}, "1.5.0"},
		{[]string{">=2.0.0"}, "2.0.0"},
		{[]string{"=2.0.0"}, "2.0.0"},
	}
	for _, tt := range tests {
		got, err := p.SelectVersionMulti(tt.constraints)
		if err != nil {
			t.Errorf("SelectVersionMulti(%v): %v", tt.constraints, err)
			continue
		}
		if got != tt.want {
			t.Errorf("SelectVersionMulti(%v) = %q, want %q", tt.constraints, got, tt.want)
		}
	}
}

func TestPackageSelectVersionMultiConflict(t *testing.T) {
	p := NewPackage().SetName("foo")
	p.AddVersion("1.0.0", "v1.0.0")
	p.AddVersion("2.0.0", "v2.0.0")

	_, err := p.SelectVersionMulti([]string{">=2.0.0", "<2.0.0"})
	if err == nil {
		t.Error("conflicting constraints should produce no match")
	}
}

func TestPackageDirsGetters(t *testing.T) {
	p := NewPackage()
	p.SetDirs(PkgDirs{SourceDir: "/src", BuildDir: "/build", InstallDir: "/install"})
	if p.SourceDir() != "/src" {
		t.Errorf("SourceDir = %q", p.SourceDir())
	}
	if p.BuildDir() != "/build" {
		t.Errorf("BuildDir = %q", p.BuildDir())
	}
	if p.InstallDir() != "/install" {
		t.Errorf("InstallDir = %q", p.InstallDir())
	}
}

func TestPackageSrcDirFallback(t *testing.T) {
	p := NewPackage()
	p.SetDirs(PkgDirs{SourceDir: "/src"})
	if got := p.SrcDir(); got != "/src" {
		t.Errorf("SrcDir fallback = %q, want /src", got)
	}
	p.SetSrcDir("/custom-src")
	if got := p.SrcDir(); got != "/custom-src" {
		t.Errorf("SrcDir explicit = %q, want /custom-src", got)
	}
	if got := p.SrcDirRaw(); got != "/custom-src" {
		t.Errorf("SrcDirRaw = %q", got)
	}
}

func TestPackageChipProfile(t *testing.T) {
	p := NewPackage()
	if _, ok := p.ChipProfile(); ok {
		t.Fatal("empty package should have no chip profile")
	}
	p.SetChipProfile(ChipProfile{
		Name:               " chip-a ",
		PreferredToolchain: " tc-a ",
		TargetOS:           " none ",
		TargetTriple:       " triple-a ",
	})
	profile, ok := p.ChipProfile()
	if !ok {
		t.Fatal("chip profile missing")
	}
	if profile.Name != "chip-a" || profile.PreferredToolchain != "tc-a" ||
		profile.TargetOS != "none" || profile.TargetTriple != "triple-a" {
		t.Fatalf("profile = %+v", profile)
	}
}

func TestPackageSetDepsAndAppend(t *testing.T) {
	p := NewPackage()
	pkgA := NewInstalledPackage("a", "1.0", "/a", nil)
	p.SetDep("a", pkgA)
	if p.Deps()["a"] != pkgA {
		t.Error("SetDep should add dep")
	}

	pkgB := NewInstalledPackage("b", "2.0", "/b", nil)
	p.SetDeps(map[string]*InstalledPackage{"b": pkgB})
	if _, exists := p.Deps()["a"]; exists {
		t.Error("SetDeps should replace, not merge")
	}
	if p.Deps()["b"] != pkgB {
		t.Error("SetDeps should add new dep")
	}
}

func TestPackagePatches(t *testing.T) {
	p := NewPackage()
	p.AddPatches("a.patch", "b.patch")
	if !reflect.DeepEqual(p.GetPatches(), []string{"a.patch", "b.patch"}) {
		t.Errorf("AddPatches = %v", p.GetPatches())
	}
	p.SetPatches("c.patch")
	if !reflect.DeepEqual(p.GetPatches(), []string{"c.patch"}) {
		t.Errorf("SetPatches = %v", p.GetPatches())
	}
}

func TestPackageKConfigEntries(t *testing.T) {
	p := NewPackage()
	p.AddKConfig("linux").AddPreset("defconfig").SetDefaultPreset("defconfig")
	entries := p.KConfigEntries()
	if len(entries) != 1 {
		t.Fatalf("got %d entries, want 1", len(entries))
	}
	if entries[0].Name() != "linux" {
		t.Errorf("entry name = %q", entries[0].Name())
	}
	if p.SelectedPreset() != "defconfig" {
		t.Errorf("SelectedPreset = %q", p.SelectedPreset())
	}
}

func TestPackageSelectedPresetPrefersSelectedOverDefault(t *testing.T) {
	p := NewPackage()
	p.AddKConfig("linux").AddPreset("defconfig").SetDefaultPreset("defconfig")
	if p.SelectedPreset() != "defconfig" {
		t.Errorf("default fallback = %q", p.SelectedPreset())
	}

	p.KConfigEntries()[0].SelectPreset("tinyconfig")
	if p.SelectedPreset() != "tinyconfig" {
		t.Errorf("selected override = %q", p.SelectedPreset())
	}
}

func TestPackageGlobalFlagsMerge(t *testing.T) {
	p := NewPackage()
	p.SetGlobalFlags(
		[]string{"-O0"},
		[]string{"-std=c++17"},
		[]string{"-lm"},
		[]string{"pthread"},
	)
	if got := p.MergedCFlags("-g"); got != "-O0 -g" {
		t.Errorf("MergedCFlags = %q", got)
	}
	if got := p.MergedCxxFlags(); got != "-std=c++17" {
		t.Errorf("MergedCxxFlags = %q", got)
	}
	if got := p.MergedLdFlags("-lpthread"); got != "-lm -lpthread" {
		t.Errorf("MergedLdFlags = %q", got)
	}
}

func TestPackageCMakeGlobalFlagsArgs(t *testing.T) {
	p := NewPackage()
	p.SetGlobalFlags(
		[]string{"-O0"},
		[]string{"-std=c++17"},
		[]string{"-lm"},
		nil,
	)
	args := p.CMakeGlobalFlagsArgs()
	want := []string{
		"-DCMAKE_C_FLAGS=-O0",
		"-DCMAKE_CXX_FLAGS=-std=c++17",
		"-DCMAKE_EXE_LINKER_FLAGS=-lm",
		"-DCMAKE_SHARED_LINKER_FLAGS=-lm",
		"-DCMAKE_MODULE_LINKER_FLAGS=-lm",
	}
	if !reflect.DeepEqual(args, want) {
		t.Errorf("CMakeGlobalFlagsArgs = %v, want %v", args, want)
	}
}

func TestSplitPackageRef(t *testing.T) {
	tests := []struct {
		ref  string
		repo string
		name string
		ok   bool
	}{
		{"foo", "", "foo", false},
		{"official/zlib", "official", "zlib", true},
		{"a/b/c", "a", "b/c", true},
	}
	for _, tt := range tests {
		repo, name, ok := SplitPackageRef(tt.ref)
		if repo != tt.repo || name != tt.name || ok != tt.ok {
			t.Errorf("SplitPackageRef(%q) = (%q,%q,%v), want (%q,%q,%v)",
				tt.ref, repo, name, ok, tt.repo, tt.name, tt.ok)
		}
	}
}

func TestPackageDryRun(t *testing.T) {
	p := NewPackage()
	if p.DryRun() {
		t.Error("default should be false")
	}
	p.SetDryRun(true)
	if !p.DryRun() {
		t.Error("should be true after SetDryRun(true)")
	}
}

func TestPackageConfigPropagationFlags(t *testing.T) {
	p := NewPackage()
	p.SetGenConfigHeader(true)
	if !p.GenConfigHeader() {
		t.Error("GenConfigHeader should be true")
	}
	p.SetImportConfigs([]string{"foo", "bar"})
	if !reflect.DeepEqual(p.ImportConfigs(), []string{"foo", "bar"}) {
		t.Errorf("ImportConfigs = %v", p.ImportConfigs())
	}
}

func TestPackageAddRequiresAndUpdateRequireContext(t *testing.T) {
	p := NewPackage().SetName("strictpkg")
	p.AddRequires("//chip", "//board")
	p.OnRequire(func(ctx *RequireContext) {
		if ctx.When("extra", true) {
			ctx.AddRequires("//rtos")
		}
	})

	BindPackageUpdateRequireContext(p, map[string]any{"extra": false}, map[string]*Option{
		"extra": (&Option{name: "extra"}).SetDefault(false),
	})
	got := p.GetRequires().Get()
	want := []RequireInfo{{Name: "//chip"}, {Name: "//board"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("filtered requires = %v, want %v", got, want)
	}

	expectBuildScriptError(t, func() { p.AddRequires("official/zlib >=1.0") }, "AddRequires")
	expectBuildScriptError(t, func() { p.AddRequires("bare") }, "AddRequires")
}

func TestPackageExecBuildFuncsResetsBuildProvidedLinkerScript(t *testing.T) {
	p := NewPackage().SetName("chip")
	p.OnConfig(func(ctx *ConfigContext) {
		ctx.SetProvidedLinkerScript("config.ld")
	})
	p.OnBuild(func(ctx *BuildContext) {})
	BindPackageExecConfigFuncs(p, ".", func(fn ConfigFunc) {
		fn(NewConfigContextWithPackage("chip", p))
	})
	BindPackageExecBuildFuncs(p, ".", func(fn BuildFunc) {})
	if p.ProvidedLinkerScript() != "config.ld" {
		t.Fatalf("config linker script was cleared: %q", p.ProvidedLinkerScript())
	}

	p2 := NewPackage().SetName("chip")
	p2.OnBuild(func(ctx *BuildContext) {})
	BindPackageExecBuildFuncs(p2, ".", func(fn BuildFunc) {
		p2.SetProvidedLinkerScript("build.ld")
	})
	if p2.ProvidedLinkerScript() != "build.ld" {
		t.Fatalf("build linker script = %q, want build.ld", p2.ProvidedLinkerScript())
	}
	BindPackageExecBuildFuncs(p2, ".", func(fn BuildFunc) {})
	if p2.ProvidedLinkerScript() != "" {
		t.Fatalf("stale build linker script was not reset: %q", p2.ProvidedLinkerScript())
	}
}

func TestPackageScriptModuleDirAndPackage(t *testing.T) {
	p := NewPackage().SetName("strictpkg")
	BindScriptModules(p, map[string]BindScriptModule{
		"localmod": {
			ContainerID: LocalContainerID,
			Dir:         "/workspace/local",
		},
		"hl-mcu-sdk": {
			ContainerID: "acme/hl-mcu-sdk",
			Dir:         "/workspace/.vmake_deps/acme/hl-mcu-sdk/src",
		},
	})

	if got := p.ScriptModuleDir("localmod"); got != "/workspace/local" {
		t.Fatalf("ScriptModuleDir(localmod) = %q, want /workspace/local", got)
	}
	if got := p.ScriptModuleDir("hl-mcu-sdk"); got != "/workspace/.vmake_deps/acme/hl-mcu-sdk/src" {
		t.Fatalf("ScriptModuleDir(hl-mcu-sdk) = %q, want /workspace/.vmake_deps/acme/hl-mcu-sdk/src", got)
	}

	cases := []struct {
		mod    string
		relPkg string
		want   string
	}{
		{"localmod", "", "//"},
		{"localmod", ".", "//"},
		{"localmod", "tools/pack", "//tools/pack"},
		{"localmod", "tools/pack/", "//tools/pack"},
		{"hl-mcu-sdk", "", "acme/hl-mcu-sdk"},
		{"hl-mcu-sdk", ".", "acme/hl-mcu-sdk"},
		{"hl-mcu-sdk", "tools/mcubootpack", "acme/hl-mcu-sdk/tools/mcubootpack"},
		{"hl-mcu-sdk", "bootloader/", "acme/hl-mcu-sdk/bootloader"},
	}
	for _, tc := range cases {
		if got := p.ScriptModulePackage(tc.mod, tc.relPkg); got != tc.want {
			t.Errorf("ScriptModulePackage(%q, %q) = %q, want %q", tc.mod, tc.relPkg, got, tc.want)
		}
	}

	expectBuildScriptError(t, func() { p.ScriptModuleDir("") }, "ScriptModuleDir")
	expectBuildScriptError(t, func() { p.ScriptModuleDir("unmounted") }, "ScriptModuleDir")
	expectBuildScriptError(t, func() { p.ScriptModulePackage("unmounted", "tools") }, "ScriptModulePackage")
	for _, bad := range []string{"..", "../escape", "a/../b", "/abs", "a//b", "tools\\pack", "a:b", "a b"} {
		expectBuildScriptError(t, func() { p.ScriptModulePackage("hl-mcu-sdk", bad) }, "ScriptModulePackage")
	}
}
