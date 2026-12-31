package pipeline

import (
	"path/filepath"
	"testing"

	"github.com/spock2300/vmake/pkg/build"
)

func TestLocalPkgKeyMatchesJoinKeyExtra(t *testing.T) {
	for _, commit := range []string{"", "abc123"} {
		key := localPkgKeyFromParts("cc", "opt=0;dbg=on;assert=on", map[string]any{"x": 1}, "flags", commit)
		want := build.JoinKeyExtra("", commit, "flags", "")
		if key.extra != want {
			t.Errorf("commit %q: extra = %q, want %q", commit, key.extra, want)
		}
		if key.buildKey() != build.BuildKey("cc", "opt=0;dbg=on;assert=on", map[string]any{"x": 1}, want) {
			t.Errorf("commit %q: build key mismatch", commit)
		}
	}
}

func TestRemotePkgKeyMatchesJoinKeyExtra(t *testing.T) {
	key := remotePkgKeyFromParts("cc", "opt=2;dbg=off;assert=off", map[string]any{"x": 1}, "1.0.0", "commit", "flags", "patch")
	want := build.JoinKeyExtra("1.0.0", "commit", "flags", "patch")
	if key.extra != want {
		t.Errorf("extra = %q, want %q", key.extra, want)
	}
	if key.buildKey() != build.BuildKey("cc", "opt=2;dbg=off;assert=off", map[string]any{"x": 1}, want) {
		t.Error("build key mismatch")
	}
}

func TestPkgKeyGolden(t *testing.T) {
	local := localPkgKeyFromParts("cc", "opt=0;dbg=on;assert=on", map[string]any{"x": 1}, "flags", "abc123")
	if got, want := local.buildKey(), "c7cbf4916e1636690c817b36eacf62b1033bf34a5eca2208324e7c520853e0a6"; got != want {
		t.Errorf("local build key = %q, want %q", got, want)
	}
	remote := remotePkgKeyFromParts("cc", "opt=2;dbg=off;assert=off", map[string]any{"x": 1}, "1.0.0", "commit", "flags", "patch")
	if got, want := remote.buildKey(), "186065c8407322bb02345a8ceef456d62b198829e1fb03877b1be991b68ce6c6"; got != want {
		t.Errorf("remote build key = %q, want %q", got, want)
	}
}

func TestLocalPkgDirsExactKey(t *testing.T) {
	opts := map[string]any{"x": 1}
	for _, commit := range []string{"", "abc123"} {
		layout, err := layoutFor(layoutInput{
			Local:      true,
			ProjectDir: "/proj",
			PkgName:    "//sub",
			RecipeDir:  "/proj/sub",
			CCKey:      "cc",
			AxesKey:    "opt=0;dbg=on;assert=on",
			Options:    opts,
			Facts:      LayoutFacts{Commit: commit, FlagsHash: "flags"},
			Ready:      true,
		})
		if err != nil {
			t.Fatal(err)
		}
		wantKey := build.BuildKey("cc", "opt=0;dbg=on;assert=on", opts, build.JoinKeyExtra("", commit, "flags", ""))
		if layout.Dirs.RecipeDir != "/proj/sub" {
			t.Errorf("commit %q: SourceDir = %q", commit, layout.Dirs.RecipeDir)
		}
		if layout.Dirs.StagingDir != "" {
			t.Errorf("commit %q: local InstallDir = %q, want empty", commit, layout.Dirs.StagingDir)
		}
		if want := build.LocalBuildDir("/proj", "//sub", wantKey); layout.Dirs.BuildDir != want {
			t.Errorf("commit %q: BuildDir = %q, want %q", commit, layout.Dirs.BuildDir, want)
		}
	}
}

func TestRemotePkgDirsExactKey(t *testing.T) {
	opts := map[string]any{"x": 1}
	material := LayoutFacts{Version: "1.0.0", Commit: "commit", FlagsHash: "flags", PatchHash: "patch"}
	wantKey := build.BuildKey("cc", "opt=2;dbg=off;assert=off", opts, build.JoinKeyExtra("1.0.0", "commit", "flags", "patch"))
	for _, member := range []string{"", "nested/member"} {
		srcDir := filepath.Join("/vd", "src", filepath.FromSlash(member))
		memberKey := "root"
		if member != "" {
			memberKey = filepath.FromSlash(member)
		}
		outBase := filepath.Join("/vd", "out", memberKey)
		layout, err := layoutFor(layoutInput{
			RecipeDir:  srcDir,
			OutputBase: outBase,
			CCKey:      "cc",
			AxesKey:    "opt=2;dbg=off;assert=off",
			Options:    opts,
			Facts:      material,
			Ready:      true,
		})
		if err != nil {
			t.Fatal(err)
		}
		output := filepath.Join(outBase, build.KeyDir(wantKey))
		if layout.Dirs.RecipeDir != srcDir {
			t.Errorf("member %q: SourceDir = %q, want %q", member, layout.Dirs.RecipeDir, srcDir)
		}
		if want := filepath.Join(output, "build"); layout.Dirs.BuildDir != want {
			t.Errorf("member %q: BuildDir = %q, want %q", member, layout.Dirs.BuildDir, want)
		}
		if want := filepath.Join(output, "install"); layout.Dirs.StagingDir != want {
			t.Errorf("member %q: InstallDir = %q, want %q", member, layout.Dirs.StagingDir, want)
		}
	}
}

func TestRemotePkgDirsMemberNotInBuildKey(t *testing.T) {
	material := LayoutFacts{Version: "1.0.0", Commit: "commit", FlagsHash: "flags", PatchHash: "patch"}
	root, err := layoutFor(layoutInput{RecipeDir: "/vd/src", OutputBase: "/vd/out/root", CCKey: "cc", AxesKey: "opt=2;dbg=off;assert=off", Facts: material, Ready: true})
	if err != nil {
		t.Fatal(err)
	}
	member, err := layoutFor(layoutInput{RecipeDir: "/vd/src/nested/member", OutputBase: "/vd/out/member", CCKey: "cc", AxesKey: "opt=2;dbg=off;assert=off", Facts: material, Ready: true})
	if err != nil {
		t.Fatal(err)
	}
	rootKey := filepath.Base(filepath.Dir(root.Dirs.BuildDir))
	memberKey := filepath.Base(filepath.Dir(member.Dirs.BuildDir))
	if rootKey != build.KeyDir(root.BuildKey) || memberKey != build.KeyDir(member.BuildKey) || root.BuildKey != member.BuildKey {
		t.Errorf("member changed build key: root=%q member=%q want=%q", rootKey, memberKey, root.BuildKey)
	}
}
