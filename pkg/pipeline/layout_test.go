package pipeline

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/build"
)

func TestLayoutForLocalExactPaths(t *testing.T) {
	material := LayoutFacts{Commit: "abc", FlagsHash: "flags"}
	wantKey := build.BuildKey("/usr/bin/cc@1", "opt=0;dbg=on;assert=on", map[string]any{"x": 1}, build.JoinKeyExtra("", "abc", "flags", ""))

	rootLayout, err := layoutFor(layoutInput{
		Local:      true,
		ProjectDir: "/src",
		PkgName:    "//",
		RecipeDir:  "/src",
		CCKey:      "/usr/bin/cc@1",
		AxesKey:    "opt=0;dbg=on;assert=on",
		Options:    map[string]any{"x": 1},
		Facts:      material,
		Ready:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join("/src", "build", wantKey[:16]); rootLayout.Dirs.BuildDir != want {
		t.Errorf("root BuildDir = %q, want %q", rootLayout.Dirs.BuildDir, want)
	}

	layout, err := layoutFor(layoutInput{
		Local:      true,
		ProjectDir: "/src",
		PkgName:    "//pkg",
		RecipeDir:  "/src/pkg",
		CCKey:      "/usr/bin/cc@1",
		AxesKey:    "opt=0;dbg=on;assert=on",
		Options:    map[string]any{"x": 1},
		Facts:      material,
		Ready:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if layout.BuildKey != wantKey {
		t.Fatalf("BuildKey = %q, want %q", layout.BuildKey, wantKey)
	}
	if layout.Dirs.RecipeDir != "/src/pkg" {
		t.Errorf("SourceDir = %q", layout.Dirs.RecipeDir)
	}
	if want := filepath.Join("/src", "build", build.LocalPackagesBuildRoot, build.LocalPkgDir("pkg"), wantKey[:16]); layout.Dirs.BuildDir != want {
		t.Errorf("BuildDir = %q, want %q", layout.Dirs.BuildDir, want)
	}
	if layout.Dirs.StagingDir != "" {
		t.Errorf("local InstallDir = %q, want empty", layout.Dirs.StagingDir)
	}
}

func TestLayoutForRemoteMemberExactPaths(t *testing.T) {
	material := LayoutFacts{Version: "1.0.0", Commit: "commit", FlagsHash: "flags", PatchHash: "patch"}
	outBase := filepath.Join("/deps", "out", "native", "root__nested-member")
	srcDir := filepath.Join("/deps", "src", "native", "root", "src", "nested", "member")
	layout, err := layoutFor(layoutInput{
		RecipeDir:  srcDir,
		OutputBase: outBase,
		CCKey:      "/usr/bin/cc@1",
		AxesKey:    "opt=2;dbg=off;assert=off",
		Options:    map[string]any{"x": 1},
		Facts:      material,
		Ready:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	wantKey := build.BuildKey("/usr/bin/cc@1", "opt=2;dbg=off;assert=off", map[string]any{"x": 1}, build.JoinKeyExtra("1.0.0", "commit", "flags", "patch"))
	output := filepath.Join(outBase, wantKey[:16])
	if layout.Dirs.RecipeDir != srcDir {
		t.Errorf("SourceDir = %q, want %q", layout.Dirs.RecipeDir, srcDir)
	}
	if want := filepath.Join(output, "build"); layout.Dirs.BuildDir != want {
		t.Errorf("BuildDir = %q, want %q", layout.Dirs.BuildDir, want)
	}
	if want := filepath.Join(output, "install"); layout.Dirs.StagingDir != want {
		t.Errorf("InstallDir = %q, want %q", layout.Dirs.StagingDir, want)
	}
}

func TestLayoutForPropagatesBuildKeyError(t *testing.T) {
	if _, err := layoutFor(layoutInput{
		Local:     true,
		RecipeDir: "/src/pkg",
		CCKey:     "cc",
		AxesKey:   "opt=0;dbg=on;assert=on",
		Options:   map[string]any{"bad": make(chan int)},
		Facts:     LayoutFacts{},
		Ready:     true,
	}); err == nil {
		t.Fatal("layoutFor accepted a non-JSON option value")
	}
}

func TestLayoutForUnknownLayoutKeepsSourceOnly(t *testing.T) {
	layout, err := layoutFor(layoutInput{
		Local:     true,
		RecipeDir: "/src/pkg",
		CCKey:     "cc",
		AxesKey:   "opt=0;dbg=on;assert=on",
		Facts:     LayoutFacts{},
		Ready:     false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if layout.Ready {
		t.Fatal("unknown layout marked ready")
	}
	if layout.Dirs.RecipeDir != "/src/pkg" {
		t.Errorf("SourceDir = %q", layout.Dirs.RecipeDir)
	}
}

func layoutKeyFor(t *testing.T, in layoutInput) string {
	t.Helper()
	layout, err := layoutFor(in)
	if err != nil {
		t.Fatal(err)
	}
	return layout.BuildKey
}

// LayoutFacts is the whole key material: every field a package kind uses must
// change its build key, so neither adapter can drop one silently.
func TestLayoutFactsCarryAllKeyMaterial(t *testing.T) {
	local := layoutInput{
		Local:     true,
		RecipeDir: "/src/app",
		CCKey:     "cc",
		AxesKey:   "opt=0;dbg=on;assert=on",
		Facts:     LayoutFacts{Commit: "c1", FlagsHash: "f1"},
		Ready:     true,
	}
	base := layoutKeyFor(t, local)
	for name, mutate := range map[string]func(*LayoutFacts){
		"commit": func(f *LayoutFacts) { f.Commit = "c2" },
		"flags":  func(f *LayoutFacts) { f.FlagsHash = "f2" },
	} {
		in := local
		mutate(&in.Facts)
		if got := layoutKeyFor(t, in); got == base {
			t.Fatalf("local %s did not change the build key", name)
		}
	}

	remote := layoutInput{
		RecipeDir:  "/deps/src/owner/src/member",
		OutputBase: "/deps/out/owner__member",
		CCKey:      "cc",
		AxesKey:    "opt=0;dbg=on;assert=on",
		Facts: LayoutFacts{
			Version: "1.0.0", Commit: "c1", FlagsHash: "f1", PatchHash: "p1", SourceLink: "/link",
		},
		Ready: true,
	}
	base = layoutKeyFor(t, remote)
	for name, mutate := range map[string]func(*LayoutFacts){
		"version": func(f *LayoutFacts) { f.Version = "2.0.0" },
		"commit":  func(f *LayoutFacts) { f.Commit = "c2" },
		"flags":   func(f *LayoutFacts) { f.FlagsHash = "f2" },
		"patch":   func(f *LayoutFacts) { f.PatchHash = "p2" },
		"link":    func(f *LayoutFacts) { f.SourceLink = "/other" },
	} {
		in := remote
		mutate(&in.Facts)
		if got := layoutKeyFor(t, in); got == base {
			t.Fatalf("remote %s did not change the build key", name)
		}
	}
}

func TestRemoteLayoutFitsWindowsPathBudget(t *testing.T) {
	const windowsPathBudget = 250
	project := "C:/" + strings.Repeat("p", 60)
	layout, err := layoutFor(layoutInput{
		RecipeDir:  project + "/.vmake_deps/src/vendor/sdk/src/nested/member",
		OutputBase: project + "/.vmake_deps/out/vendor/sdk__nested-membe-0123456789ab",
		CCKey:      "cc",
		AxesKey:    "opt=2;dbg=off;assert=off",
		Options:    map[string]any{"x": 1},
		Facts:      LayoutFacts{Version: "1.0.0", Commit: "commit", FlagsHash: "flags", PatchHash: "patch"},
		Ready:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(layout.BuildKey) != 64 {
		t.Errorf("BuildKey = %q, want the full 64-character identity", layout.BuildKey)
	}
	if got := filepath.Base(filepath.Dir(layout.Dirs.BuildDir)); len(got) != 16 {
		t.Errorf("key directory = %q, want 16 characters", got)
	}
	deepest := filepath.Join(layout.Dirs.BuildDir,
		"cmake", "CMakeFiles", "CMakeScratch", "TryCompile-1234abcd",
		"CMakeFiles", "CMakeTmp", "CMakeLists.txt")
	if len(deepest) >= windowsPathBudget {
		t.Fatalf("deepest CMake path is %d characters, want under %d: %s", len(deepest), windowsPathBudget, deepest)
	}
}
