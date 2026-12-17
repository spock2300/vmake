package build

import (
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestBuildKeyERejectsUnsupportedOptions(t *testing.T) {
	if _, err := BuildKeyE("cc", "opt=0;dbg=on;assert=on", map[string]any{"bad": make(chan int)}, ""); err == nil {
		t.Fatal("BuildKeyE accepted a non-JSON option value")
	}
}

func TestBuildKeyDeterministic(t *testing.T) {
	opts := map[string]any{"a": 1, "b": "x"}
	k1 := BuildKey("/usr/bin/gcc", "opt=0;dbg=on;assert=on", opts, "")
	k2 := BuildKey("/usr/bin/gcc", "opt=0;dbg=on;assert=on", opts, "")
	if k1 != k2 {
		t.Errorf("BuildKey not deterministic: %q vs %q", k1, k2)
	}
}

func TestBuildKeyDiffersOnToolchain(t *testing.T) {
	opts := map[string]any{"a": 1}
	k1 := BuildKey("/usr/bin/gcc", "opt=0;dbg=on;assert=on", opts, "")
	k2 := BuildKey("/usr/bin/arm-gcc", "opt=0;dbg=on;assert=on", opts, "")
	if k1 == k2 {
		t.Error("BuildKey should differ when toolchain differs")
	}
}

func TestBuildKeyDiffersOnMode(t *testing.T) {
	opts := map[string]any{"a": 1}
	k1 := BuildKey("gcc", "opt=0;dbg=on;assert=on", opts, "")
	k2 := BuildKey("gcc", "opt=2;dbg=off;assert=off", opts, "")
	if k1 == k2 {
		t.Error("BuildKey should differ when mode differs")
	}
}

func TestBuildKeyDiffersOnOptions(t *testing.T) {
	k1 := BuildKey("gcc", "opt=0;dbg=on;assert=on", map[string]any{"a": 1}, "")
	k2 := BuildKey("gcc", "opt=0;dbg=on;assert=on", map[string]any{"a": 2}, "")
	if k1 == k2 {
		t.Error("BuildKey should differ when option value differs")
	}
}

func TestBuildKeyOrderIndependent(t *testing.T) {
	k1 := BuildKey("gcc", "opt=0;dbg=on;assert=on", map[string]any{"a": 1, "b": 2}, "")
	k2 := BuildKey("gcc", "opt=0;dbg=on;assert=on", map[string]any{"b": 2, "a": 1}, "")
	if k1 != k2 {
		t.Errorf("BuildKey should be order-independent for options: %q vs %q", k1, k2)
	}
}

func TestBuildKeyEmpty(t *testing.T) {
	k := BuildKey("", "", nil, "")
	if k == "" {
		t.Error("BuildKey should produce non-empty hash for empty input")
	}
}

func TestBuildKeyDiffersOnExtra(t *testing.T) {
	opts := map[string]any{"a": 1}
	k1 := BuildKey("gcc", "opt=0;dbg=on;assert=on", opts, JoinKeyExtra("1.0.0", "abc", "h1", ""))
	k2 := BuildKey("gcc", "opt=0;dbg=on;assert=on", opts, JoinKeyExtra("1.1.0", "abc", "h1", ""))
	k3 := BuildKey("gcc", "opt=0;dbg=on;assert=on", opts, JoinKeyExtra("1.0.0", "def", "h1", ""))
	k4 := BuildKey("gcc", "opt=0;dbg=on;assert=on", opts, JoinKeyExtra("1.0.0", "abc", "h2", ""))
	k5 := BuildKey("gcc", "opt=0;dbg=on;assert=on", opts, JoinKeyExtra("1.0.0", "abc", "h1", "p1"))
	if k1 == k2 || k1 == k3 || k1 == k4 || k1 == k5 {
		t.Error("BuildKey should differ when version/commit/globalFlags/patchHash differ")
	}
	if BuildKey("gcc", "opt=0;dbg=on;assert=on", opts, "") == k1 {
		t.Error("BuildKey should differ between empty and non-empty extra")
	}
}

func TestSchedulerUsesPackageLayoutKeys(t *testing.T) {
	layouts := map[string]*PackageLayout{
		"p": {
			Dirs:     api.PkgDirs{SourceDir: "/src/p", BuildDir: "/stable/output"},
			BuildKey: "revision-and-flags",
			Ready:    true,
		},
		"q": {
			Dirs:     api.PkgDirs{SourceDir: "/src/q", BuildDir: "/stable/q"},
			BuildKey: "q-key",
			Ready:    true,
		},
	}
	s := makeTestScheduler(testSchedulerSpec{
		Toolchain: &toolchain.Toolchain{Name: "test"},
		Packages:  testPackageSpecsFromLayouts(layouts),
		Tools:     &ResolvedTools{CC: "/tool/cc", identity: "tool-content"},
	})
	for name, layout := range layouts {
		info, ok := s.GetPkgInfo(name)
		if !ok {
			t.Fatalf("missing package info for %s", name)
		}
		if info.BuildKey != layout.BuildKey {
			t.Fatalf("%s key = %s, want %s", name, info.BuildKey, layout.BuildKey)
		}
		if info.BuildDir != layout.Dirs.BuildDir {
			t.Fatalf("%s output dir = %s, want %s", name, info.BuildDir, layout.Dirs.BuildDir)
		}
	}
}

func TestBuildCompileArgsBasic(t *testing.T) {
	opts := &CompileOptions{
		Includes: []string{"/inc1", "/inc2"},
		Defines:  []string{"FOO=1", "BAR"},
	}
	args := BuildCompileArgs(opts, "obj.o", "src.c", []string{"-Wall", "-O2"}, "dep.d")

	want := []string{"-c", "-MMD", "-MP", "-MF", "dep.d", "-o", "obj.o",
		"-I/inc1", "-I/inc2", "-DFOO=1", "-DBAR", "-Wall", "-O2", "src.c"}
	if !sliceEqual(args, want) {
		t.Errorf("BuildCompileArgs = %v\nwant %v", args, want)
	}
}

func TestBuildCompileArgsNoDepFile(t *testing.T) {
	opts := &CompileOptions{}
	args := BuildCompileArgs(opts, "o", "s", nil, "")
	for _, a := range args {
		if a == "-MMD" || a == "-MP" || a == "-MF" {
			t.Errorf("dep file args should be omitted when depPath empty, got %v", args)
		}
	}
}

func TestJoinKeyExtraHasFourComponents(t *testing.T) {
	if got, want := JoinKeyExtra("v", "c", "f", "p"), "v\x00c\x00f\x00p\x00"; got != want {
		t.Fatalf("JoinKeyExtra = %q, want %q", got, want)
	}
}

func TestLinkPolicyVersionScriptFlag(t *testing.T) {
	p := LinkPolicy{VersionScript: "/path/export.map"}
	got := p.versionScriptFlag()
	want := "-Wl,--version-script=/path/export.map"
	if got != want {
		t.Errorf("versionScriptFlag = %q, want %q", got, want)
	}
}

func TestLinkPolicyVersionScriptFlagEmpty(t *testing.T) {
	p := LinkPolicy{}
	if got := p.versionScriptFlag(); got != "" {
		t.Errorf("empty VersionScript should produce empty flag, got %q", got)
	}
}

func TestLinkPolicyExcludeLibsFlag(t *testing.T) {
	p := LinkPolicy{ExcludeLibs: []string{"libfoo", "libbar"}}
	got := p.excludeLibsFlag()
	want := "-Wl,--exclude-libs=libfoo,libbar"
	if got != want {
		t.Errorf("excludeLibsFlag = %q, want %q", got, want)
	}
}

func TestLinkPolicyExcludeLibsFlagEmpty(t *testing.T) {
	p := LinkPolicy{}
	if got := p.excludeLibsFlag(); got != "" {
		t.Errorf("empty ExcludeLibs should produce empty, got %q", got)
	}
}

func TestLinkPolicyBindingFlags(t *testing.T) {
	tests := []struct {
		mode string
		want []string
	}{
		{"static", []string{"-Wl,-Bsymbolic"}},
		{"static-functions", []string{"-Wl,-Bsymbolic-functions"}},
		{"", nil},
		{"invalid", nil},
	}
	for _, tt := range tests {
		p := LinkPolicy{SymbolBinding: tt.mode}
		got := p.bindingFlags()
		if !sliceEqual(got, tt.want) {
			t.Errorf("bindingFlags(%q) = %v, want %v", tt.mode, got, tt.want)
		}
	}
}

func TestNewLinker(t *testing.T) {
	tools := &ResolvedTools{CC: "/usr/bin/gcc", AR: "/usr/bin/ar"}
	l := NewLinker(tools)
	if l == nil {
		t.Fatal("NewLinker returned nil")
	}
}

func TestNewCompiler(t *testing.T) {
	tools := &ResolvedTools{CC: "/usr/bin/gcc", CXX: "/usr/bin/g++"}
	c := NewCompiler(tools)
	if c == nil {
		t.Fatal("NewCompiler returned nil")
	}
}

func sliceEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestHashGlobalFlagsStableDigest(t *testing.T) {
	flags := [4][]string{
		{"-DFOO", "-I/inc"},
		{"-DBAR"},
		{"-Wl,x"},
		{"m"},
	}
	if got, want := HashGlobalFlags(flags), "1523b5449d88a2f0"; got != want {
		t.Fatalf("HashGlobalFlags = %q, want digest %q", got, want)
	}
	if HashGlobalFlags(flags) == HashGlobalFlags([4][]string{}) {
		t.Fatal("empty and non-empty global flags share a hash")
	}
}

func TestPackageLayoutPkgInfoDropsUnreadyBuildState(t *testing.T) {
	ready := PackageLayout{
		Dirs:     api.PkgDirs{SourceDir: "/src/app", BuildDir: "/src/app/build/key", InstallDir: "/stage"},
		BuildKey: "key",
		Ready:    true,
	}
	info := ready.PkgInfo()
	if info.BuildKey != "key" || info.BuildDir != "/src/app/build/key" {
		t.Fatalf("ready PkgInfo = %+v", info)
	}
	unready := ready
	unready.Ready = false
	info = unready.PkgInfo()
	if info.BuildKey != "" || info.BuildDir != "" {
		t.Fatalf("unready PkgInfo = %+v, want no build directory or key", info)
	}
	if info.SourceDir != "/src/app" {
		t.Fatalf("unready PkgInfo lost the source dir: %+v", info)
	}
}
