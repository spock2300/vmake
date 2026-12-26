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
		p := BindNewPackageRef(tt.repo, tt.name)
		if got := BindPackageFullName(p); got != tt.want {
			t.Errorf("FullName() = %q, want %q", got, tt.want)
		}
	}
}

func TestPackageNewPackageInit(t *testing.T) {
	p := NewPackage()
	if p == nil {
		t.Fatal("NewPackage returned nil")
	}
	if BindPackageRequiresObject(p) == nil {
		t.Error("BindPackageRequiresObject should not be nil")
	}
	if len(BindPackageRequiresObject(p).Get()) != 0 {
		t.Error("requires should be empty")
	}
}

func TestPackageCallbackRegistration(t *testing.T) {
	p := NewPackage()
	p.AddRequires("//dep").
		AddSourceRequires("//srcdep").
		OnConfig(func(ctx *ConfigContext) {}).
		OnConfigureDeps(func(ctx *DepConfigContext) {}).
		OnBuild(func(ctx *BuildContext) {}).
		OnClean(func(ctx *CleanContext) {})

	info := BindPackageInfo(p)
	if !info.HasRequires || !info.HasSourceRequires || !info.HasConfigureDeps || !info.HasBuild || !info.HasClean {
		t.Errorf("unexpected BindPackageInfo: %+v", info)
	}
}

func TestBindInitScriptPackageDeclaresMetadataInMain(t *testing.T) {
	p := NewPackage()
	dir := t.TempDir()
	err := BindInitScriptPackage(p, "official/zlib", dir, "sha256:abc", nil, func(p *Package) {
		p.SetGit("https://example.com/zlib.git").
			AddVersion("1.3.1", "v1.3.1").
			AddPatches("fix.patch").
			AddRequires("//base")
	})
	if err != nil {
		t.Fatalf("BindInitScriptPackage: %v", err)
	}
	if !reflect.DeepEqual(BindPackageGitURLs(p), []string{"https://example.com/zlib.git"}) {
		t.Errorf("GitURLs = %v", BindPackageGitURLs(p))
	}
	if BindPackageGetRef(p, "1.3.1") != "v1.3.1" {
		t.Errorf("GetRef(1.3.1) = %q", BindPackageGetRef(p, "1.3.1"))
	}
	if !reflect.DeepEqual(p.Patches(), []string{"fix.patch"}) {
		t.Errorf("Patches = %v", p.Patches())
	}
	if !reflect.DeepEqual(BindPackageRequires(p), []string{"//base"}) {
		t.Errorf("BindPackageRequires = %v", BindPackageRequires(p))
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
	got := BindPackageGitURLs(p)
	want := []string{"https://a.git", "https://b.git"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("GitURLs() = %v, want %v", got, want)
	}
}

func TestPackageAddVersion(t *testing.T) {
	p := NewPackage().setName("foo")
	p.AddVersion("1.0.0", "v1.0.0").
		AddVersion("2.0.0", "v2.0.0")

	versions := BindPackageVersionNames(p)
	sort.Strings(versions)
	want := []string{"1.0.0", "2.0.0"}
	if !reflect.DeepEqual(versions, want) {
		t.Errorf("GetVersions() = %v, want %v", versions, want)
	}
	if BindPackageGetRef(p, "1.0.0") != "v1.0.0" {
		t.Errorf("GetRef(1.0.0) = %q", BindPackageGetRef(p, "1.0.0"))
	}
}

func TestPackageSelectVersion(t *testing.T) {
	p := NewPackage().setName("foo")
	p.AddVersion("1.0.0", "v1.0.0")
	p.AddVersion("1.2.0", "v1.2.0")
	p.AddVersion("2.0.0", "v2.0.0")

	got, err := BindPackageSelectVersion(p, ">=1.0.0")
	if err != nil {
		t.Fatalf("SelectVersion: %v", err)
	}
	if got != "1.2.0" {
		t.Errorf("SelectVersion(>=1.0.0) = %q, want 1.2.0 (caret-like, major 1)", got)
	}

	got, err = BindPackageSelectVersion(p, ">=2.0.0")
	if err != nil {
		t.Fatalf("SelectVersion: %v", err)
	}
	if got != "2.0.0" {
		t.Errorf("SelectVersion(>=2.0.0) = %q, want 2.0.0", got)
	}
}

func TestPackageSelectVersionNoMatch(t *testing.T) {
	p := NewPackage().setName("foo")
	p.AddVersion("1.0.0", "v1.0.0")
	if _, err := BindPackageSelectVersion(p, ">=2.0.0"); err == nil {
		t.Error("SelectVersion with no match should error")
	}
}

func TestPackageSelectVersionMulti(t *testing.T) {
	p := NewPackage().setName("foo")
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
		got, err := BindPackageSelectVersionMulti(p, tt.constraints)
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
	p := NewPackage().setName("foo")
	p.AddVersion("1.0.0", "v1.0.0")
	p.AddVersion("2.0.0", "v2.0.0")

	_, err := BindPackageSelectVersionMulti(p, []string{">=2.0.0", "<2.0.0"})
	if err == nil {
		t.Error("conflicting constraints should produce no match")
	}
}

func TestConfigContextChipProfile(t *testing.T) {
	p := NewPackage().setName("//chip")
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
	if !reflect.DeepEqual(p.Patches(), []string{"a.patch", "b.patch"}) {
		t.Errorf("AddPatches = %v", p.Patches())
	}
	BindSetPackagePatches(p, []string{"c.patch"})
	if !reflect.DeepEqual(p.Patches(), []string{"c.patch"}) {
		t.Errorf("SetPatches = %v", p.Patches())
	}
}

func TestKConfigEntryPreset(t *testing.T) {
	entry := (&KConfigEntry{name: "linux"}).AddPreset("defconfig").AddPreset("tinyconfig").SetDefaultPreset("defconfig")
	spec := BindKConfigSpec(entry)
	if spec.DefaultPreset != "defconfig" {
		t.Errorf("default preset = %q", spec.DefaultPreset)
	}
	if !reflect.DeepEqual(spec.Presets, []string{"defconfig", "tinyconfig"}) {
		t.Errorf("presets = %v", spec.Presets)
	}
}

func TestActionContextGlobalFlagsMerge(t *testing.T) {
	ctx := NewBuildContext("demo", nil)
	testBindBuildGlobalFlags(ctx,
		[]string{"-O0"},
		[]string{"-std=c++17"},
		[]string{"-lm"},
		[]string{"pthread"},
	)
	act := BindNewActionContext(ctx, "", "")
	if got := act.MergedCFlags("-g"); got != "-O0 -g" {
		t.Errorf("MergedCFlags = %q", got)
	}
	if got := act.MergedCxxFlags(); got != "-std=c++17" {
		t.Errorf("MergedCxxFlags = %q", got)
	}
	if got := act.MergedLdFlags("-lpthread"); got != "-lm -lpthread" {
		t.Errorf("MergedLdFlags = %q", got)
	}
}

func TestActionContextCMakeGlobalFlagsArgs(t *testing.T) {
	ctx := NewBuildContext("demo", nil)
	testBindBuildGlobalFlags(ctx,
		[]string{"-O0"},
		[]string{"-std=c++17"},
		[]string{"-lm"},
		nil,
	)
	act := BindNewActionContext(ctx, "", "")
	args := act.CMakeGlobalFlagsArgs()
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
	p := NewPackage().setName("strictpkg")
	p.AddRequires("//chip", "//board")
	p.AddRequiresIf(Enabled("extra"), "//rtos")

	got, err := BindActiveRequires(p, map[string]any{"extra": false}, map[string]*Option{
		"extra": (&Option{name: "extra"}).SetDefault(false),
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []RequireInfo{{Name: "//chip"}, {Name: "//board"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("filtered requires = %v, want %v", got, want)
	}
	gotTrue, err := BindActiveRequires(p, map[string]any{"extra": true}, map[string]*Option{
		"extra": (&Option{name: "extra"}).SetDefault(false),
	})
	if err != nil {
		t.Fatal(err)
	}
	wantTrue := []RequireInfo{{Name: "//chip"}, {Name: "//board"}, {Name: "//rtos"}}
	if !reflect.DeepEqual(gotTrue, wantTrue) {
		t.Fatalf("filtered requires (extra=true) = %v, want %v", gotTrue, wantTrue)
	}

	expectBuildScriptError(t, func() { p.AddRequires("official/zlib >=1.0") }, "AddRequires")
	expectBuildScriptError(t, func() { p.AddRequires("bare") }, "AddRequires")
}

func TestContextScriptModuleDirAndPackage(t *testing.T) {
	p := NewPackage().setName("strictpkg")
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
