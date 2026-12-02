package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeCLIFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCrossContainerScriptHelpersCLI(t *testing.T) {
	t.Run("consumer imports exported helper with transitive internal and root helper", func(t *testing.T) {
		root := canonicalTempDir(t)
		vmakeDir := canonicalTempDir(t)

		writeCLIFiles(t, root, map[string]string{
			"vendor_mods/sdkc/vmake.json": `{
				"script": {
					"module": "sdkc",
					"root": ".",
					"exports": ["."]
				}
			}`,
			"vendor_mods/sdkc/root.go": `package sdkc
func Tag() string { return "ROOT_C" }
`,
			"vendor_mods/sdkb/vmake.json": `{
				"modules": {
					"local/sdkc": {"path": "../sdkc"}
				},
				"script": {
					"module": "sdkb",
					"root": ".",
					"exports": ["buildlib/pub"],
					"imports": ["local/sdkc"]
				}
			}`,
			"vendor_mods/sdkb/buildlib/internal/priv/priv.go": `package priv
func Name() string { return "PRIV_B" }
`,
			"vendor_mods/sdkb/buildlib/pub/pub.go": `package pub
import (
	"sdkb/buildlib/internal/priv"
	"sdkc"
)
func Defines() []string {
	return []string{"HELPER_TAG=" + priv.Name() + "_" + sdkc.Tag()}
}
`,
			"vmake.json": `{
				"roots": ["//"],
				"modules": {
					"local/sdkb": {"path": "./vendor_mods/sdkb"}
				},
				"script": {
					"imports": ["local/sdkb"]
				}
			}`,
			"src/main.c": `int main(void) { return 0; }
`,
			"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"sdkb/buildlib/pub"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").
			SetKind(api.TargetBinary).
			AddFiles("src/main.c").
			AddDefines(pub.Defines())
	})
}
`,
		})

		stdout, stderr, code := runCLI(t, root, vmakeDir, nil, "inspect")
		if code != 0 {
			t.Fatalf("inspect failed (code=%d): stderr=%s stdout=%s", code, stderr, stdout)
		}
		if !strings.Contains(stdout, "HELPER_TAG=PRIV_B_ROOT_C") {
			t.Fatalf("inspect output missing expected define from cross-container helper:\n%s", stdout)
		}
	})

	t.Run("consumer blocked from importing private helper even when public helper loads it", func(t *testing.T) {
		root := canonicalTempDir(t)
		vmakeDir := canonicalTempDir(t)

		writeCLIFiles(t, root, map[string]string{
			"vendor_mods/sdkb/vmake.json": `{
				"script": {
					"module": "sdkb",
					"root": ".",
					"exports": ["buildlib/api"]
				}
			}`,
			"vendor_mods/sdkb/buildlib/internal/priv/priv.go": `package priv
func Secret() string { return "SECRET" }
`,
			"vendor_mods/sdkb/buildlib/api/api.go": `package api
import "sdkb/buildlib/internal/priv"
func Val() string { return priv.Secret() }
`,
			"vmake.json": `{
				"roots": ["//"],
				"modules": {
					"local/sdkb": {"path": "./vendor_mods/sdkb"}
				},
				"script": {
					"imports": ["local/sdkb"]
				}
			}`,
			"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	sdkapi "sdkb/buildlib/api"
	"sdkb/buildlib/internal/priv"
)
func Main(p *api.Package) {
	_ = sdkapi.Val()
	_ = priv.Secret()
}
`,
		})

		_, stderr, code := runCLI(t, root, vmakeDir, nil, "inspect")
		if code == 0 {
			t.Fatal("expected inspect to fail when directly importing private helper")
		}
		if !strings.Contains(stderr, "not exported") {
			t.Fatalf("stderr = %q, want 'not exported'", stderr)
		}
	})

	t.Run("config list succeeds without pre-resolving script.imports", func(t *testing.T) {
		root := canonicalTempDir(t)
		vmakeDir := canonicalTempDir(t)

		writeCLIFiles(t, root, map[string]string{
			"vmake.json": `{
				"roots": ["//"],
				"modules": {
					"local/missing": {"path": "./does-not-exist"}
				},
				"script": {
					"imports": ["local/missing"]
				}
			}`,
			"configs/default.json": `{"description": "default config"}`,
			"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}
`,
		})

		stdout, stderr, code := runCLI(t, root, vmakeDir, nil, "config", "list")
		if code != 0 {
			t.Fatalf("config list failed (code=%d): stderr=%s stdout=%s", code, stderr, stdout)
		}
		if !strings.Contains(stdout, "default") {
			t.Fatalf("config list stdout = %q, want default", stdout)
		}
	})
}

func TestScriptDigestIncrementalVoidAndExplainCLI(t *testing.T) {
	root := canonicalTempDir(t)
	vmakeDir := canonicalTempDir(t)

	writeCLIFiles(t, root, map[string]string{
		"vendor_mods/sdk/vmake.json": `{
			"script": {
				"module": "sdk",
				"root": ".",
				"exports": ["helper"]
			}
		}`,
		"vendor_mods/sdk/helper/helper.go": `package helper
func Tag() string { return "EXT_V1" }
`,
		"localhelp/localhelp.go": `package localhelp
func Prefix() string { return "LOC_V1" }
`,
		"vmake.json": `{
			"roots": ["//"],
			"modules": {
				"local/sdk": {"path": "./vendor_mods/sdk"}
			},
			"script": {
				"module": "myapp",
				"root": ".",
				"imports": ["local/sdk"]
			}
		}`,
		"in.txt":     "payload\n",
		"src/main.c": "int main(void) { return 0; }\n",
		"build.go": `package main

import (
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
	"myapp/localhelp"
	"sdk/helper"
)

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").
			SetKind(api.TargetBinary).
			AddFiles("src/main.c")

		ctx.Target("pack").
			SetKind(api.TargetVoid).
			AddInputs("in.txt").
			AddOutputs(api.BuildDirToken + "/pack.txt").
			SetBuildFunc(func(p *api.Package) error {
				out := filepath.Join(p.BuildDir(), "pack.txt")
				return os.WriteFile(out, []byte(localhelp.Prefix()+":"+helper.Tag()), 0644)
			})

		ctx.Target("always").
			SetKind(api.TargetVoid).
			SetBuildFunc(func(p *api.Package) error {
				marker := filepath.Join(p.BuildDir(), "always.log")
				f, err := os.OpenFile(marker, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
				if err != nil {
					return err
				}
				defer f.Close()
				_, err = f.WriteString("run\n")
				return err
			})
	})
}
`,
	})

	runBuild := func(args ...string) (string, string) {
		t.Helper()
		stdout, stderr, code := runCLI(t, root, vmakeDir, nil, args...)
		if code != 0 {
			t.Fatalf("vmake %v failed (code=%d): stderr=%s stdout=%s", args, code, stderr, stdout)
		}
		return stdout, stderr
	}

	findBuildKeyDir := func() string {
		t.Helper()
		entries, err := os.ReadDir(filepath.Join(root, "build"))
		if err != nil {
			t.Fatalf("read build dir: %v", err)
		}
		var keys []string
		for _, e := range entries {
			if e.IsDir() {
				keys = append(keys, e.Name())
			}
		}
		if len(keys) != 1 {
			t.Fatalf("expected exactly 1 build key dir, got %v", keys)
		}
		return filepath.Join(root, "build", keys[0])
	}

	readPack := func(buildKeyDir string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(buildKeyDir, "pack.txt"))
		if err != nil {
			t.Fatalf("read pack.txt: %v", err)
		}
		return string(data)
	}

	alwaysRuns := func(buildKeyDir string) int {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(buildKeyDir, "always.log"))
		if err != nil {
			t.Fatalf("read always.log: %v", err)
		}
		return strings.Count(string(data), "run\n")
	}

	// 1. Initial build.
	runBuild("build", "--explain")
	keyDir := findBuildKeyDir()
	if got := readPack(keyDir); got != "LOC_V1:EXT_V1" {
		t.Fatalf("pack.txt = %q, want LOC_V1:EXT_V1", got)
	}
	if got := alwaysRuns(keyDir); got != 1 {
		t.Fatalf("always runs = %d, want 1", got)
	}

	// 2. Comment-only edit in build.go and helpers: no BuildDir rotation, no recompile, no pack rerun, always still runs.
	writeCLIFiles(t, root, map[string]string{
		"vendor_mods/sdk/helper/helper.go": "// external comment\npackage helper\n\nfunc Tag() string { return \"EXT_V1\" }\n",
		"localhelp/localhelp.go":           "// local comment\npackage localhelp\n\nfunc Prefix() string { return \"LOC_V1\" }\n",
	})
	stdout, _ := runBuild("build", "--explain")
	if got := findBuildKeyDir(); got != keyDir {
		t.Fatalf("BuildDir rotated on comment edit: %s vs %s", got, keyDir)
	}
	if strings.Contains(stdout, "EXPLAIN") {
		t.Fatalf("comment-only edit unexpectedly rebuilt an action:\n%s", stdout)
	}
	if got := alwaysRuns(keyDir); got != 2 {
		t.Fatalf("non-incremental void should still run on every build: got %d, want 2", got)
	}

	// 3. Logic edit in same-container helper: only pack reruns with exact explain reason, C target stays cached, BuildDir unchanged.
	writeCLIFiles(t, root, map[string]string{
		"localhelp/localhelp.go": `package localhelp
func Prefix() string { return "LOC_V2" }
`,
	})
	stdout, _ = runBuild("build", "--explain")
	if got := findBuildKeyDir(); got != keyDir {
		t.Fatalf("BuildDir rotated on local helper edit: %s vs %s", got, keyDir)
	}
	if !strings.Contains(stdout, "EXPLAIN //:pack: build script or imported helper changed") {
		t.Fatalf("expected explain reason for //:pack on local helper edit, got:\n%s", stdout)
	}
	if strings.Contains(stdout, "EXPLAIN //:app") || strings.Contains(stdout, "main.c") {
		t.Fatalf("unrelated C target rebuilt on helper edit:\n%s", stdout)
	}
	if got := readPack(keyDir); got != "LOC_V2:EXT_V1" {
		t.Fatalf("pack.txt = %q, want LOC_V2:EXT_V1", got)
	}

	// 4. Logic edit in cross-container helper: only pack reruns with exact explain reason, C target stays cached, BuildDir unchanged.
	writeCLIFiles(t, root, map[string]string{
		"vendor_mods/sdk/helper/helper.go": `package helper
func Tag() string { return "EXT_V2" }
`,
	})
	stdout, _ = runBuild("build", "--explain")
	if got := findBuildKeyDir(); got != keyDir {
		t.Fatalf("BuildDir rotated on cross-container helper edit: %s vs %s", got, keyDir)
	}
	if !strings.Contains(stdout, "EXPLAIN //:pack: build script or imported helper changed") {
		t.Fatalf("expected explain reason for //:pack on cross-container helper edit, got:\n%s", stdout)
	}
	if strings.Contains(stdout, "EXPLAIN //:app") || strings.Contains(stdout, "main.c") {
		t.Fatalf("unrelated C target rebuilt on cross-container helper edit:\n%s", stdout)
	}
	if got := readPack(keyDir); got != "LOC_V2:EXT_V2" {
		t.Fatalf("pack.txt = %q, want LOC_V2:EXT_V2", got)
	}

	// 5. Logic edit in build.go itself: only pack reruns with exact explain reason, C target stays cached, BuildDir unchanged.
	buildGoPath := filepath.Join(root, "build.go")
	buildGoBytes, err := os.ReadFile(buildGoPath)
	if err != nil {
		t.Fatal(err)
	}
	updatedBuildGo := strings.Replace(string(buildGoBytes), `":"+helper.Tag()`, `"/"+helper.Tag()`, 1)
	if err := os.WriteFile(buildGoPath, []byte(updatedBuildGo), 0644); err != nil {
		t.Fatal(err)
	}
	stdout, _ = runBuild("build", "--explain")
	if got := findBuildKeyDir(); got != keyDir {
		t.Fatalf("BuildDir rotated on build.go edit: %s vs %s", got, keyDir)
	}
	if !strings.Contains(stdout, "EXPLAIN //:pack: build script or imported helper changed") {
		t.Fatalf("expected explain reason for //:pack on build.go edit, got:\n%s", stdout)
	}
	if strings.Contains(stdout, "EXPLAIN //:app") || strings.Contains(stdout, "main.c") {
		t.Fatalf("unrelated C target rebuilt on build.go edit:\n%s", stdout)
	}
	if got := readPack(keyDir); got != "LOC_V2/EXT_V2" {
		t.Fatalf("pack.txt = %q, want LOC_V2/EXT_V2", got)
	}
}
