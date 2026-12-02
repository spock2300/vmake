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

	t.Run("ScriptModuleDir and ScriptModulePackage work across all phases, dry-run, dev_roots, and external repo aliases", func(t *testing.T) {
		sdkRoot := canonicalTempDir(t)
		consumerRoot := canonicalTempDir(t)
		vmakeDir := canonicalTempDir(t)

		sdkFiles := map[string]string{
			"vmake.json": `{
				"dev_roots": ["//selftest"],
				"exports": {
					"tools/pack": "//tools/pack"
				},
				"script": {
					"module": "hl-mcu-sdk",
					"root": "scripts",
					"exports": ["buildlib/fw"]
				}
			}`,
			"scripts/assets/layout.txt": "SCHEMA_V1\n",
			"scripts/buildlib/fw/fw.go": `package fw
import (
	"os"
	"path/filepath"
	"strings"
	"github.com/spock2300/vmake/pkg/api"
)

const Module = "hl-mcu-sdk"

func SchemaContent(p *api.Package) string {
	data, err := os.ReadFile(filepath.Join(p.ScriptModuleDir(Module), "assets", "layout.txt"))
	if err != nil {
		panic(err)
	}
	return strings.TrimSpace(string(data))
}

func ToolPkg(p *api.Package) string {
	return p.ScriptModulePackage(Module, "tools/pack")
}

func RootPkg(p *api.Package) string {
	return p.ScriptModulePackage(Module, ".")
}
`,
			"tools/pack/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("pack_mode").SetType(api.OptionString).SetDefault("std")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("packer").
			SetKind(api.TargetStatic).
			AddFiles("pack.c").
			AddDefines("PACK_MODE_" + ctx.String("pack_mode"))
	})
}
`,
			"tools/pack/pack.c": `int pack_val(void);
int pack_val(void) { return 42; }
`,
			"selftest/build.go": `package main
import (
	"os"
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
	"hl-mcu-sdk/buildlib/fw"
)
func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires(fw.ToolPkg(p))
	})
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("schema_tag").SetType(api.OptionString).SetDefault(fw.SchemaContent(p))
	})
	p.OnConfigureDeps(func(ctx *api.DepConfigContext) {
		ctx.SetDefault(fw.ToolPkg(p), "pack_mode", "dev")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("selftest_app").
			SetKind(api.TargetBinary).
			AddFiles("main.c").
			AddDeps(fw.ToolPkg(p) + ":packer").
			AddDefines(
				"SCHEMA="+fw.SchemaContent(p),
				"TOOL_PKG="+fw.ToolPkg(p),
				"ROOT_PKG="+fw.RootPkg(p),
			)
	})
	p.OnInstall(func(ctx *api.InstallContext) {
		marker := filepath.Join(p.BuildDir(), "install_marker.txt")
		_ = os.WriteFile(marker, []byte(fw.ToolPkg(p)+"|"+fw.SchemaContent(p)), 0644)
	})
	p.OnClean(func(ctx *api.CleanContext) {
		marker := filepath.Join(p.SourceDir(), ".clean_marker")
		_ = os.WriteFile(marker, []byte(fw.ToolPkg(p)+"|"+fw.SchemaContent(p)), 0644)
	})
}
`,
			"selftest/main.c": `extern int pack_val(void);
int main(void) { return pack_val() - 42; }
`,
		}
		writeCLIFiles(t, sdkRoot, sdkFiles)

		// 1. Local dev_roots self-test inside the SDK container itself.
		stdout, stderr, code := runCLI(t, sdkRoot, vmakeDir, nil, "inspect")
		if code != 0 {
			t.Fatalf("sdk dev_roots inspect failed (code=%d): stderr=%s stdout=%s", code, stderr, stdout)
		}
		for _, want := range []string{"SCHEMA=SCHEMA_V1", "TOOL_PKG=//tools/pack", "ROOT_PKG=//"} {
			if !strings.Contains(stdout, want) {
				t.Fatalf("sdk dev_roots inspect missing %q:\n%s", want, stdout)
			}
		}

		stdout, stderr, code = runCLI(t, sdkRoot, vmakeDir, nil, "query", "targets")
		if code != 0 {
			t.Fatalf("sdk dev_roots query targets failed (code=%d): stderr=%s stdout=%s", code, stderr, stdout)
		}
		if !strings.Contains(stdout, "selftest_app") {
			t.Fatalf("sdk dev_roots query targets missing selftest_app:\n%s", stdout)
		}

		stdout, stderr, code = runCLI(t, sdkRoot, vmakeDir, nil, "config", "check")
		if code != 0 {
			t.Fatalf("sdk dev_roots config check failed (code=%d): stderr=%s stdout=%s", code, stderr, stdout)
		}

		// 2. External product container referencing the same SDK under an arbitrary repo alias ("altrepo/custom-sdk").
		relSDK, err := filepath.Rel(consumerRoot, sdkRoot)
		if err != nil {
			t.Fatal(err)
		}
		writeCLIFiles(t, consumerRoot, map[string]string{
			"vmake.json": `{
				"roots": ["//"],
				"modules": {
					"altrepo/custom-sdk": {"path": "` + filepath.ToSlash(relSDK) + `"}
				},
				"script": {
					"module": "product-fw",
					"root": ".",
					"imports": ["altrepo/custom-sdk"]
				}
			}`,
			"main.c": `extern int pack_val(void);
int main(void) { return pack_val() - 42; }
`,
			"build.go": `package main
import (
	"os"
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
	"hl-mcu-sdk/buildlib/fw"
)
func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires(fw.ToolPkg(p))
	})
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("schema_tag").SetType(api.OptionString).SetDefault(fw.SchemaContent(p))
	})
	p.OnConfigureDeps(func(ctx *api.DepConfigContext) {
		ctx.SetDefault(fw.ToolPkg(p), "pack_mode", "ext")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("product_app").
			SetKind(api.TargetBinary).
			AddFiles("main.c").
			AddDeps(fw.ToolPkg(p) + ":packer").
			AddDefines(
				"SCHEMA="+fw.SchemaContent(p),
				"TOOL_PKG="+fw.ToolPkg(p),
				"ROOT_PKG="+fw.RootPkg(p),
				"OWN_PKG="+p.ScriptModulePackage("product-fw", "sub"),
			)
	})
	p.OnInstall(func(ctx *api.InstallContext) {
		marker := filepath.Join(p.SourceDir(), ".install_marker")
		_ = os.WriteFile(marker, []byte(fw.ToolPkg(p)+"|"+fw.SchemaContent(p)), 0644)
	})
	p.OnClean(func(ctx *api.CleanContext) {
		marker := filepath.Join(p.SourceDir(), ".clean_marker")
		_ = os.WriteFile(marker, []byte(fw.ToolPkg(p)+"|"+fw.SchemaContent(p)), 0644)
	})
}
`,
		})

		stdout, stderr, code = runCLI(t, consumerRoot, vmakeDir, nil, "inspect")
		if code != 0 {
			t.Fatalf("consumer inspect failed (code=%d): stderr=%s stdout=%s", code, stderr, stdout)
		}
		for _, want := range []string{
			"SCHEMA=SCHEMA_V1",
			"TOOL_PKG=altrepo/custom-sdk/tools/pack",
			"ROOT_PKG=altrepo/custom-sdk",
			"OWN_PKG=//sub",
		} {
			if !strings.Contains(stdout, want) {
				t.Fatalf("consumer inspect missing %q:\n%s", want, stdout)
			}
		}

		stdout, stderr, code = runCLI(t, consumerRoot, vmakeDir, nil, "query", "targets")
		if code != 0 {
			t.Fatalf("consumer query targets failed (code=%d): stderr=%s stdout=%s", code, stderr, stdout)
		}
		if !strings.Contains(stdout, "product_app") {
			t.Fatalf("consumer query targets missing product_app:\n%s", stdout)
		}

		stdout, stderr, code = runCLI(t, consumerRoot, vmakeDir, nil, "config", "check")
		if code != 0 {
			t.Fatalf("consumer config check failed (code=%d): stderr=%s stdout=%s", code, stderr, stdout)
		}

		stdout, stderr, code = runCLI(t, consumerRoot, vmakeDir, nil, "build", "--install")
		if code != 0 {
			t.Fatalf("consumer build --install failed (code=%d): stderr=%s stdout=%s", code, stderr, stdout)
		}
		installMarker, err := os.ReadFile(filepath.Join(consumerRoot, ".install_marker"))
		if err != nil {
			t.Fatalf("read OnInstall marker: %v", err)
		}
		if string(installMarker) != "altrepo/custom-sdk/tools/pack|SCHEMA_V1" {
			t.Fatalf("OnInstall marker = %q, want altrepo/custom-sdk/tools/pack|SCHEMA_V1", string(installMarker))
		}

		stdout, stderr, code = runCLI(t, consumerRoot, vmakeDir, nil, "clean")
		if code != 0 {
			t.Fatalf("consumer clean failed (code=%d): stderr=%s stdout=%s", code, stderr, stdout)
		}
		cleanMarker, err := os.ReadFile(filepath.Join(consumerRoot, ".clean_marker"))
		if err != nil {
			t.Fatalf("read OnClean marker: %v", err)
		}
		if string(cleanMarker) != "altrepo/custom-sdk/tools/pack|SCHEMA_V1" {
			t.Fatalf("OnClean marker = %q, want altrepo/custom-sdk/tools/pack|SCHEMA_V1", string(cleanMarker))
		}

		// 3. Unmounted modulePath or invalid relPkg raises a BuildScriptError.
		errRoot := canonicalTempDir(t)
		writeCLIFiles(t, errRoot, map[string]string{
			"vmake.json": `{"roots": ["//"]}`,
			"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) {
		_ = p.ScriptModuleDir("not-mounted")
	})
}
`,
		})
		_, stderr, code = runCLI(t, errRoot, vmakeDir, nil, "inspect")
		if code == 0 || !strings.Contains(stderr, "not mounted") {
			t.Fatalf("unmounted ScriptModuleDir: code=%d stderr=%q, want non-zero with 'not mounted'", code, stderr)
		}

		badRelRoot := canonicalTempDir(t)
		writeCLIFiles(t, badRelRoot, map[string]string{
			"vmake.json": `{
				"roots": ["//"],
				"script": {"module": "badrel", "root": "."}
			}`,
			"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) {
		_ = p.ScriptModulePackage("badrel", "../escape")
	})
}
`,
		})
		_, stderr, code = runCLI(t, badRelRoot, vmakeDir, nil, "inspect")
		if code == 0 || !strings.Contains(stderr, "invalid relative package path") {
			t.Fatalf("invalid relPkg ScriptModulePackage: code=%d stderr=%q, want non-zero with 'invalid relative package path'", code, stderr)
		}
	})
}
