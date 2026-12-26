package kconfig

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unsafe"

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
	if unmaterialized.Identity() == otherUnit.Identity() {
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

func TestPlanConflictDetectionAcrossSourceAndSharedArtifactPaths(t *testing.T) {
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
	plan := NewPlan()
	if err := plan.Add(base); err != nil {
		t.Fatal(err)
	}
	if err := plan.Add(same); err != nil {
		t.Fatalf("identical shared source claims conflicted: %v", err)
	}
	if err := plan.Add(different); err == nil {
		t.Fatal("different shared source claims did not conflict")
	}
	patchedEntry := (&api.KConfigEntry{}).SetSrcDir(dir).SetKConfigPatches(map[string]string{"CONFIG_A": "CONFIG_A=m"})
	patched, err := NewClaim(ClaimOptions{Entry: patchedEntry, Unit: "b", Package: "//app", Intent: Intent{Text: "A=y\n"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.Add(patched); err == nil {
		t.Fatal("different patches on shared source claim did not conflict")
	}

	sharedBuild := t.TempDir()
	artEntry := (&api.KConfigEntry{}).SetSrcDir(dir).SetBuildConfigPath("kconfig/.config")
	artA, err := NewClaim(ClaimOptions{Entry: artEntry, Unit: "a", Package: "//lib", BuildDir: sharedBuild, Intent: Intent{Text: "A=y\n"}})
	if err != nil {
		t.Fatal(err)
	}
	artBSame, err := NewClaim(ClaimOptions{Entry: artEntry, Unit: "b", Package: "//lib", BuildDir: sharedBuild, Intent: Intent{Text: "A=y\n"}})
	if err != nil {
		t.Fatal(err)
	}
	artBDiff, err := NewClaim(ClaimOptions{Entry: artEntry, Unit: "b", Package: "//lib", BuildDir: sharedBuild, Intent: Intent{Text: "A=n\n"}})
	if err != nil {
		t.Fatal(err)
	}
	artPlan := NewPlan()
	if err := artPlan.Add(artA); err != nil {
		t.Fatal(err)
	}
	if err := artPlan.Add(artBSame); err != nil {
		t.Fatalf("shared BuildDir identical artifact claims conflicted: %v", err)
	}
	if err := artPlan.Add(artBDiff); err == nil {
		t.Fatal("shared BuildDir conflicting artifact claims did not conflict")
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
	pkg := api.BindNewTestPackage("//app", "")
	pkg.OnConfig(func(c *api.ConfigContext) { c.KConfig("cfg").SetBuildConfigPath("../outside.config") })
	_, err := api.BindEvalConfig(pkg, "//app", t.TempDir())
	if _, ok := err.(*api.BuildScriptError); !ok || !strings.Contains(err.Error(), "BuildDir") {
		t.Fatalf("error = %T %v, want script error about BuildDir containment", err, err)
	}
}

func TestScriptRejectsEscapingConfigPath(t *testing.T) {
	pkg := api.BindNewTestPackage("//app", "")
	pkg.OnConfig(func(c *api.ConfigContext) { c.KConfig("cfg").SetConfigPath("../outside.config") })
	_, err := api.BindEvalConfig(pkg, "//app", t.TempDir())
	if _, ok := err.(*api.BuildScriptError); !ok || !strings.Contains(err.Error(), "SrcDir") {
		t.Fatalf("error = %T %v, want script error about SrcDir containment", err, err)
	}
}

func setRawConfigPath(t *testing.T, entry *api.KConfigEntry, path string) {
	t.Helper()
	field := reflect.ValueOf(entry).Elem().FieldByName("configPath")
	reflect.NewAt(field.Type(), unsafe.Pointer(field.UnsafeAddr())).Elem().SetString(path)
}

func TestClaimDefensivelyRejectsInvalidConfigPath(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside.config")
	if err := os.WriteFile(outside, []byte("OUTSIDE"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"../outside.config", "/abs.config", `..\outside.config`, "a/../b.config", "bad\x00.config"} {
		t.Run(raw, func(t *testing.T) {
			entry := (&api.KConfigEntry{}).SetSrcDir(src)
			setRawConfigPath(t, entry, raw)
			if _, err := NewClaim(ClaimOptions{Entry: entry, Unit: "u", Package: "//p", Intent: Intent{Text: "CONFIG_X=y\n"}}); err == nil || !strings.Contains(err.Error(), "SrcDir") {
				t.Fatalf("NewClaim err = %v, want SrcDir containment", err)
			}
			if got := SourceConfigPath(entry, src); got != "" {
				t.Fatalf("SourceConfigPath = %q, want empty", got)
			}
			if _, ok := ReadFile(entry, src); ok {
				t.Fatal("ReadFile read an invalid config path")
			}
			called := false
			_, err := GeneratePreset(PresetRequest{
				Entry:          entry,
				SelectedPreset: "defconfig",
				SourceDir:      src,
				RequirePreset:  true,
				RunMake: func(string, map[string]string, ...string) error {
					called = true
					return nil
				},
			})
			if err == nil || called {
				t.Fatalf("GeneratePreset err = %v, make called = %v", err, called)
			}
		})
	}
	data, err := os.ReadFile(outside)
	if err != nil || string(data) != "OUTSIDE" {
		t.Fatalf("outside file changed: %q, %v", data, err)
	}
}

func TestClaimAcceptsValidConfigPaths(t *testing.T) {
	src := t.TempDir()
	for _, rel := range []string{".config", ".other", "custom.config", "blocked/.config"} {
		entry := (&api.KConfigEntry{}).SetSrcDir(src).SetConfigPath(rel)
		claim, err := NewClaim(ClaimOptions{Entry: entry, Unit: "u", Package: "//p", Intent: Intent{Text: "CONFIG_X=y\n"}})
		if err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
		want := filepath.Join(src, filepath.FromSlash(rel))
		if claim.Path() != want {
			t.Errorf("%s: Path = %q, want %q", rel, claim.Path(), want)
		}
	}
}

func TestClaimRejectsConfigPathSymlinkEscapes(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	outsideDir := filepath.Join(root, "outside")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outsideDir, "outside.config")
	if err := os.WriteFile(outsideFile, []byte("CONFIG_OUTSIDE=y\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(src, "link.config")); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	if err := os.Symlink("link.config", filepath.Join(src, "chain.config")); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(src, "blocked")); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	if err := os.Symlink(filepath.Join(root, "missing-outside.config"), filepath.Join(src, "missing-link.config")); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	missingOutside := filepath.Join(outsideDir, "missing.config")
	cases := []struct {
		name, configPath string
	}{
		{"file symlink", "link.config"},
		{"file symlink missing target", "missing-link.config"},
		{"symlink chain", "chain.config"},
		{"directory symlink existing target", "blocked/outside.config"},
		{"directory symlink missing target", "blocked/missing.config"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entry := (&api.KConfigEntry{}).SetSrcDir(src).SetConfigPath(tc.configPath)
			if got := SourceConfigPath(entry, src); got != "" {
				t.Fatalf("SourceConfigPath = %q, want empty", got)
			}
			if data, ok := ReadFile(entry, src); ok || data != "" {
				t.Fatalf("ReadFile = %q, %v; want false", data, ok)
			}
			if _, err := NewClaim(ClaimOptions{Entry: entry, Unit: "u", Package: "//p", Intent: Intent{Text: "CONFIG_NEW=y\n"}}); err == nil || !strings.Contains(err.Error(), "SrcDir") || !strings.Contains(strings.ToLower(err.Error()), "escape") {
				t.Fatalf("NewClaim err = %v, want SrcDir escape", err)
			}
			called := false
			_, err := GeneratePreset(PresetRequest{
				Entry:          entry,
				SelectedPreset: "defconfig",
				SourceDir:      src,
				RequirePreset:  true,
				RunMake: func(_ string, env map[string]string, _ ...string) error {
					called = true
					return os.WriteFile(env["KCONFIG_CONFIG"], []byte("CONFIG_WRITTEN=y\n"), 0o600)
				},
			})
			if err == nil || called || !strings.Contains(err.Error(), "SrcDir") {
				t.Fatalf("GeneratePreset err = %v, called = %v", err, called)
			}
			safe := (&api.KConfigEntry{}).SetSrcDir(src).SetConfigPath(".config")
			called = false
			_, err = GeneratePreset(PresetRequest{
				Entry:          safe,
				SelectedPreset: "defconfig",
				SourceDir:      src,
				ConfigPath:     filepath.Join(src, filepath.FromSlash(tc.configPath)),
				RequirePreset:  true,
				RunMake: func(_ string, env map[string]string, _ ...string) error {
					called = true
					return os.WriteFile(env["KCONFIG_CONFIG"], []byte("CONFIG_WRITTEN=y\n"), 0o600)
				},
			})
			if err == nil || called || !strings.Contains(err.Error(), "SrcDir") {
				t.Fatalf("GeneratePreset explicit ConfigPath err = %v, called = %v", err, called)
			}
			if data, err := os.ReadFile(outsideFile); err != nil || string(data) != "CONFIG_OUTSIDE=y\n" {
				t.Fatalf("outside file changed: %q, %v", data, err)
			}
			if _, err := os.Stat(missingOutside); !os.IsNotExist(err) {
				t.Fatalf("missing outside file was created: %v", err)
			}
			if _, err := os.Stat(filepath.Join(root, "missing-outside.config")); !os.IsNotExist(err) {
				t.Fatalf("missing symlink target was created: %v", err)
			}
		})
	}
}

func TestClaimRejectsConfigPathSymlinkLoop(t *testing.T) {
	src := t.TempDir()
	if err := os.Symlink("b.config", filepath.Join(src, "a.config")); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	if err := os.Symlink("a.config", filepath.Join(src, "b.config")); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	entry := (&api.KConfigEntry{}).SetSrcDir(src).SetConfigPath("a.config")
	if got := SourceConfigPath(entry, src); got != "" {
		t.Fatalf("SourceConfigPath = %q, want empty", got)
	}
	if _, err := NewClaim(ClaimOptions{Entry: entry, Unit: "u", Package: "//p", Intent: Intent{Text: "CONFIG_NEW=y\n"}}); err == nil {
		t.Fatal("NewClaim accepted a symlink loop")
	}
	called := false
	_, err := GeneratePreset(PresetRequest{
		Entry:          entry,
		SelectedPreset: "defconfig",
		SourceDir:      src,
		RequirePreset:  true,
		RunMake: func(string, map[string]string, ...string) error {
			called = true
			return nil
		},
	})
	if err == nil || called {
		t.Fatalf("GeneratePreset err = %v, called = %v", err, called)
	}
}

func TestClaimAllowsConfigPathSymlinkInsideSrcDir(t *testing.T) {
	src := t.TempDir()
	target := filepath.Join(src, "sub", "real.config")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("CONFIG_OLD=y\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(src, "link.config")
	if err := os.Symlink(filepath.Join("sub", "real.config"), link); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	entry := (&api.KConfigEntry{}).SetSrcDir(src).SetConfigPath("link.config")
	realSrc, err := filepath.EvalSymlinks(src)
	if err != nil {
		t.Fatal(err)
	}
	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	_ = realSrc
	if got := SourceConfigPath(entry, src); got != realTarget {
		t.Fatalf("SourceConfigPath = %q, want %q", got, realTarget)
	}
	if data, ok := ReadFile(entry, src); !ok || data != "CONFIG_OLD=y\n" {
		t.Fatalf("ReadFile = %q, %v", data, ok)
	}
	claim, err := NewClaim(ClaimOptions{Entry: entry, Unit: "u", Package: "//p", Intent: Intent{Text: "CONFIG_NEW=y\n"}})
	if err != nil {
		t.Fatal(err)
	}
	if claim.Path() != realTarget {
		t.Fatalf("claim path = %q, want %q", claim.Path(), realTarget)
	}
	generated, err := GeneratePreset(PresetRequest{
		Entry:          entry,
		SelectedPreset: "defconfig",
		SourceDir:      src,
		RequirePreset:  true,
		RunMake: func(_ string, env map[string]string, _ ...string) error {
			if env["KCONFIG_CONFIG"] != filepath.ToSlash(realTarget) {
				t.Fatalf("KCONFIG_CONFIG = %q, want %q", env["KCONFIG_CONFIG"], realTarget)
			}
			return os.WriteFile(realTarget, []byte("CONFIG_NEW=y\n"), 0o600)
		},
	})
	if err != nil || !generated {
		t.Fatalf("GeneratePreset = %v, %v", generated, err)
	}
	if data, err := os.ReadFile(realTarget); err != nil || string(data) != "CONFIG_NEW=y\n" {
		t.Fatalf("target = %q, %v", data, err)
	}
	if got, err := os.Readlink(link); err != nil || got != filepath.Join("sub", "real.config") {
		t.Fatalf("symlink changed: %q, %v", got, err)
	}
}

func TestClaimConfigPathStaysInsideSrcDirAlias(t *testing.T) {
	realSrc := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(realSrc, alias); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	entry := (&api.KConfigEntry{}).SetSrcDir(alias).SetConfigPath("blocked/.config")
	canonicalRoot, err := filepath.EvalSymlinks(realSrc)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(canonicalRoot, "blocked", ".config")
	if got := SourceConfigPath(entry, alias); got != want {
		t.Fatalf("SourceConfigPath = %q, want %q", got, want)
	}
	claim, err := NewClaim(ClaimOptions{Entry: entry, Unit: "u", Package: "//p", Intent: Intent{Text: "CONFIG_X=y\n"}})
	if err != nil {
		t.Fatal(err)
	}
	if claim.Path() != want {
		t.Fatalf("claim path = %q, want %q", claim.Path(), want)
	}
}

func TestClaimAllowsMissingParentInsideSrcDir(t *testing.T) {
	src := t.TempDir()
	entry := (&api.KConfigEntry{}).SetSrcDir(src).SetConfigPath("newdir/.config")
	want := filepath.Join(src, "newdir", ".config")
	if got := SourceConfigPath(entry, src); got != want {
		t.Fatalf("SourceConfigPath = %q, want %q", got, want)
	}
	claim, err := NewClaim(ClaimOptions{Entry: entry, Unit: "u", Package: "//p", Intent: Intent{Text: "CONFIG_NEW=y\n"}})
	if err != nil {
		t.Fatal(err)
	}
	if claim.Path() != want {
		t.Fatalf("claim path = %q, want %q", claim.Path(), want)
	}
	generated, err := GeneratePreset(PresetRequest{
		Entry:          entry,
		SelectedPreset: "defconfig",
		SourceDir:      src,
		RequirePreset:  true,
		RunMake: func(_ string, env map[string]string, _ ...string) error {
			if env["KCONFIG_CONFIG"] != filepath.ToSlash(want) {
				t.Fatalf("KCONFIG_CONFIG = %q, want %q", env["KCONFIG_CONFIG"], want)
			}
			return os.WriteFile(want, []byte("CONFIG_NEW=y\n"), 0o600)
		},
	})
	if err != nil || !generated {
		t.Fatalf("GeneratePreset = %v, %v", generated, err)
	}
	if data, err := os.ReadFile(want); err != nil || string(data) != "CONFIG_NEW=y\n" {
		t.Fatalf("config = %q, %v", data, err)
	}
}
