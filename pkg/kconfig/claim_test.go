package kconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func TestValidateBuildConfigPath(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want string
		ok   bool
	}{
		{"", "", true},
		{"kconfig/config.txt", "kconfig/config.txt", true},
		{"kconfig//nested/./file.txt", "kconfig/nested/file.txt", true},
		{"/abs/config.txt", "", false},
		{"../escape.txt", "", false},
		{"kconfig/../../escape.txt", "", false},
		{".", "", false},
		{"..", "", false},
		{`kconfig\config.txt`, "kconfig/config.txt", true},
		{`\\server\share\x`, "", false},
	} {
		got, err := ValidateBuildConfigPath(tc.raw)
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("ValidateBuildConfigPath(%q) = %q, %v; want %q ok=%v", tc.raw, got, err, tc.want, tc.ok)
		}
	}
}

func TestClaimArtifactIdentityAcrossMaterialization(t *testing.T) {
	entry := (&api.KConfigEntry{}).SetSrcDir(t.TempDir()).SetBuildConfigPath("kconfig/config.txt")
	unmaterialized, err := NewClaim(ClaimOptions{Entry: entry, Unit: "alpha", Package: "//alpha", Intent: Intent{Text: "A=y\n"}})
	if err != nil {
		t.Fatal(err)
	}
	buildDir := filepath.Join(t.TempDir(), "build")
	materialized, err := NewClaim(ClaimOptions{Entry: entry, Unit: "alpha", Package: "//alpha", Intent: Intent{Text: "A=y\n"}, BuildDir: buildDir})
	if err != nil {
		t.Fatal(err)
	}
	if unmaterialized.Identity() != materialized.Identity() {
		t.Fatalf("artifact identity changed across materialization: %q vs %q", unmaterialized.Identity(), materialized.Identity())
	}
	if unmaterialized.Path() != "" || materialized.Path() != filepath.Join(buildDir, "kconfig", "config.txt") {
		t.Fatalf("artifact paths = %q / %q", unmaterialized.Path(), materialized.Path())
	}
	otherUnit, err := NewClaim(ClaimOptions{Entry: entry, Unit: "beta", Package: "//alpha", Intent: Intent{Text: "B=y\n"}})
	if err != nil {
		t.Fatal(err)
	}
	if unmaterialized.Identity() == otherUnit.Identity() || unmaterialized.Conflicts(otherUnit) {
		t.Fatal("distinct unit artifacts collided")
	}
	otherPkg, err := NewClaim(ClaimOptions{Entry: entry, Unit: "alpha", Package: "//beta", Intent: Intent{Text: "B=y\n"}})
	if err != nil {
		t.Fatal(err)
	}
	if unmaterialized.Identity() == otherPkg.Identity() {
		t.Fatal("distinct package artifacts collided")
	}
}

func TestClaimConflictPredicate(t *testing.T) {
	dir := t.TempDir()
	entry := (&api.KConfigEntry{}).SetSrcDir(dir)
	base, err := NewClaim(ClaimOptions{Entry: entry, Unit: "a", Package: "//app", Intent: Intent{Text: "A=y\n"}})
	if err != nil {
		t.Fatal(err)
	}
	same, err := NewClaim(ClaimOptions{Entry: entry, Unit: "b", Package: "//app", Intent: Intent{Text: "A=y\n"}})
	if err != nil {
		t.Fatal(err)
	}
	different, err := NewClaim(ClaimOptions{Entry: entry, Unit: "b", Package: "//app", Intent: Intent{Text: "A=n\n"}})
	if err != nil {
		t.Fatal(err)
	}
	if base.Conflicts(same) {
		t.Fatal("identical shared source claims conflicted")
	}
	if !base.Conflicts(different) {
		t.Fatal("different shared source claims did not conflict")
	}
	patchedEntry := (&api.KConfigEntry{}).SetSrcDir(dir).SetKConfigPatches(map[string]string{"CONFIG_A": "CONFIG_A=m"})
	patched, err := NewClaim(ClaimOptions{Entry: patchedEntry, Unit: "b", Package: "//app", Intent: Intent{Text: "A=y\n"}})
	if err != nil {
		t.Fatal(err)
	}
	if !base.Conflicts(patched) {
		t.Fatal("different patches on shared source claim did not conflict")
	}
}

func TestArtifactPresetOutput(t *testing.T) {
	for _, rel := range []string{".config", "kconfig/.config", "kconfig/config.txt"} {
		src, build := t.TempDir(), t.TempDir()
		entry := (&api.KConfigEntry{}).SetSrcDir(src).SetBuildConfigPath(rel)
		claim, err := NewClaim(ClaimOptions{Entry: entry, SourceDir: src, BuildDir: build, Intent: Intent{Preset: "defconfig"}})
		if err != nil {
			t.Fatal(err)
		}
		calls := 0
		for i := 0; i < 2; i++ {
			generated, err := claim.Ensure(filepath.Dir(src), "", true, func(dir string, env map[string]string, args ...string) error {
				calls++
				path := env["KCONFIG_CONFIG"]
				if dir != src || path != filepath.ToSlash(filepath.Join(build, rel)) {
					t.Fatalf("dir=%s KCONFIG_CONFIG=%q", dir, path)
				}
				return os.WriteFile(path, []byte("CONFIG_TEST=y\n"), 0644)
			})
			if err != nil || generated != (i == 0) || calls != 1 {
				t.Fatalf("%s: generated=%t calls=%d err=%v", rel, generated, calls, err)
			}
		}
	}
}

func TestScriptRejectsEscapingBuildConfigPath(t *testing.T) {
	pkg := api.NewPackage().SetName("//app")
	pkg.OnConfig(func(c *api.ConfigContext) { c.KConfig("cfg").SetBuildConfigPath("../outside.config") })
	_, err := api.BindEvalConfig(pkg, "//app", t.TempDir())
	if _, ok := err.(*api.BuildScriptError); !ok || !strings.Contains(err.Error(), "BuildDir") {
		t.Fatalf("error = %T %v, want script error about BuildDir containment", err, err)
	}
}
