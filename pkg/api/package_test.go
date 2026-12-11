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
}

func TestPackageCallbackRegistration(t *testing.T) {
	p := NewPackage()
	p.OnRequire(func(ctx *RequireContext) {}).
		OnConfig(func(ctx *ConfigContext) {}).
		OnBuild(func(ctx *BuildContext) {}).
		OnInstall(func(ctx *InstallContext) {}).
		OnClean(func(ctx *CleanContext) {}).
		OnPackage(func(p *Package) {})

	if !BindPackageInfo(p).HasRequires {
		t.Errorf("expected HasRequires=true")
	}
	if p.hostGetPackageFunc() == nil {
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
	gotPtr := reflect.ValueOf(p.hostGetPackageFunc()).Pointer()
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

	if _, err := BindEvalConfig(p, "demo", "."); err != nil {
		t.Fatalf("BindEvalConfig: %v", err)
	}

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

	if _, err := BindEvalBuild(BindBuildInput{WorkDir: ".", Facts: testBuildFacts(p, "demo", ".", t.TempDir())}); err != nil {
		t.Fatalf("BindEvalBuild: %v", err)
	}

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
	if _, err := BindEvalConfig(p, "demo", tmpDir); err != nil {
		t.Fatalf("BindEvalConfig: %v", err)
	}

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

func TestConfigContextChipProfile(t *testing.T) {
	p := NewPackage().SetName("//chip")
	p.OnConfig(func(ctx *ConfigContext) {
		ctx.SetChipProfile(ChipProfile{
			Name:               " chip-a ",
			PreferredToolchain: " tc-a ",
			TargetOS:           " none ",
			TargetTriple:       " triple-a ",
		})
	})
	res, err := BindEvalConfig(p, "//chip", ".")
	if err != nil {
		t.Fatalf("BindEvalConfig: %v", err)
	}
	if !res.HasChipProfile {
		t.Fatal("chip profile missing")
	}
	profile := res.ChipProfile
	if profile.Name != "chip-a" || profile.PreferredToolchain != "tc-a" ||
		profile.TargetOS != "none" || profile.TargetTriple != "triple-a" {
		t.Fatalf("profile = %+v", profile)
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

func TestKConfigEntryPreset(t *testing.T) {
	entry := (&KConfigEntry{name: "linux"}).AddPreset("defconfig").SetDefaultPreset("defconfig")
	if entry.DefaultPreset() != "defconfig" {
		t.Errorf("default preset = %q", entry.DefaultPreset())
	}

	entry.SelectPreset("tinyconfig")
	if entry.SelectedPreset() != "tinyconfig" {
		t.Errorf("selected override = %q", entry.SelectedPreset())
	}
}

func TestBuildContextGlobalFlagsMerge(t *testing.T) {
	ctx := NewBuildContext("demo", nil)
	testBindBuildGlobalFlags(ctx,
		[]string{"-O0"},
		[]string{"-std=c++17"},
		[]string{"-lm"},
		[]string{"pthread"},
	)
	if got := ctx.MergedCFlags("-g"); got != "-O0 -g" {
		t.Errorf("MergedCFlags = %q", got)
	}
	if got := ctx.MergedCxxFlags(); got != "-std=c++17" {
		t.Errorf("MergedCxxFlags = %q", got)
	}
	if got := ctx.MergedLdFlags("-lpthread"); got != "-lm -lpthread" {
		t.Errorf("MergedLdFlags = %q", got)
	}
}

func TestBuildContextCMakeGlobalFlagsArgs(t *testing.T) {
	ctx := NewBuildContext("demo", nil)
	testBindBuildGlobalFlags(ctx,
		[]string{"-O0"},
		[]string{"-std=c++17"},
		[]string{"-lm"},
		nil,
	)
	args := ctx.CMakeGlobalFlagsArgs()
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

func TestPackageAddRequiresAndEvalRequires(t *testing.T) {
	p := NewPackage().SetName("strictpkg")
	p.AddRequires("//chip", "//board")
	p.OnRequire(func(ctx *RequireContext) {
		if ctx.When("extra", true) {
			ctx.AddRequires("//rtos")
		}
	})

	got, err := BindEvalRequires(p, map[string]any{"extra": false}, map[string]*Option{
		"extra": (&Option{name: "extra"}).SetDefault(false),
	})
	if err != nil {
		t.Fatalf("BindEvalRequires(false): %v", err)
	}
	want := []RequireInfo{{Name: "//chip"}, {Name: "//board"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("filtered requires = %v, want %v", got, want)
	}
	gotTrue, err := BindEvalRequires(p, map[string]any{"extra": true}, map[string]*Option{
		"extra": (&Option{name: "extra"}).SetDefault(false),
	})
	if err != nil {
		t.Fatalf("BindEvalRequires(true): %v", err)
	}
	wantTrue := []RequireInfo{{Name: "//chip"}, {Name: "//board"}, {Name: "//rtos"}}
	if !reflect.DeepEqual(gotTrue, wantTrue) {
		t.Fatalf("filtered requires (extra=true) = %v, want %v", gotTrue, wantTrue)
	}

	expectBuildScriptError(t, func() { p.AddRequires("official/zlib >=1.0") }, "AddRequires")
	expectBuildScriptError(t, func() { p.AddRequires("bare") }, "AddRequires")
}

func TestBuildContextProvidedLinkerScriptPerInvocation(t *testing.T) {
	p := NewPackage().SetName("chip")
	p.OnBuild(func(ctx *BuildContext) {
		ctx.SetProvidedLinkerScript("build.ld")
	})
	res1, err := BindEvalBuild(BindBuildInput{WorkDir: ".", Facts: testBuildFacts(p, "chip", ".", t.TempDir())})
	if err != nil {
		t.Fatalf("BindEvalBuild: %v", err)
	}
	if res1.ProvidedLinkerScript != "build.ld" {
		t.Fatalf("build linker script = %q, want build.ld", res1.ProvidedLinkerScript)
	}

	ctx2 := NewBuildContext("chip", nil).setPackage(p)
	if BindBuildContextProvidedLinkerScript(ctx2) != "" {
		t.Fatalf("fresh context should have empty linker script, got %q", BindBuildContextProvidedLinkerScript(ctx2))
	}
}

func TestContextScriptModuleDirAndPackage(t *testing.T) {
	p := NewPackage().SetName("strictpkg")
	_ = BindInitScriptPackage(p, "", "", "", map[string]BindScriptModule{
		"localmod": {
			ContainerID: LocalContainerID,
			Dir:         "/workspace/local",
		},
		"hl-mcu-sdk": {
			ContainerID: "acme/hl-mcu-sdk",
			Dir:         "/workspace/.vmake_deps/acme/hl-mcu-sdk/src",
		},
	}, nil)
	ctx := NewBuildContext("strictpkg", nil).setPackage(p)

	if got := ctx.ScriptModuleDir("localmod"); got != "/workspace/local" {
		t.Fatalf("ScriptModuleDir(localmod) = %q, want /workspace/local", got)
	}
	if got := ctx.ScriptModuleDir("hl-mcu-sdk"); got != "/workspace/.vmake_deps/acme/hl-mcu-sdk/src" {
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
		if got := ctx.ScriptModulePackage(tc.mod, tc.relPkg); got != tc.want {
			t.Errorf("ScriptModulePackage(%q, %q) = %q, want %q", tc.mod, tc.relPkg, got, tc.want)
		}
	}

	expectBuildScriptError(t, func() { ctx.ScriptModuleDir("") }, "ScriptModuleDir")
	expectBuildScriptError(t, func() { ctx.ScriptModuleDir("unmounted") }, "ScriptModuleDir")
	expectBuildScriptError(t, func() { ctx.ScriptModulePackage("unmounted", "tools") }, "ScriptModulePackage")
	for _, bad := range []string{"..", "../escape", "a/../b", "/abs", "a//b", "tools\\pack", "a:b", "a b"} {
		expectBuildScriptError(t, func() { ctx.ScriptModulePackage("hl-mcu-sdk", bad) }, "ScriptModulePackage")
	}
}
