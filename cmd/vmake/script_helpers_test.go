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
