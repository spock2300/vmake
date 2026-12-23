package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/lockfile"
	"github.com/spock2300/vmake/pkg/pipeline"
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
	p.AddRequires(fw.ToolPkg(p))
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
		marker := filepath.Join(ctx.BuildDir(), "install_marker.txt")
		_ = os.WriteFile(marker, []byte(fw.ToolPkg(p)+"|"+fw.SchemaContent(p)), 0644)
	})
	p.OnClean(func(ctx *api.CleanContext) {
		marker := filepath.Join(ctx.RecipeDir(), ".clean_marker")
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

		stdout, stderr, code = runCLI(t, sdkRoot, vmakeDir, nil, "deps", "graph", "--targets")
		if code != 0 {
			t.Fatalf("sdk dev_roots deps graph --targets failed (code=%d): stderr=%s stdout=%s", code, stderr, stdout)
		}
		if !strings.Contains(stdout, "selftest_app") {
			t.Fatalf("sdk dev_roots deps graph --targets missing selftest_app:\n%s", stdout)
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
	p.AddRequires(fw.ToolPkg(p))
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
				"OWN_PKG="+ctx.ScriptModulePackage("product-fw", "sub"),
			)
	})
	p.OnInstall(func(ctx *api.InstallContext) {
		marker := filepath.Join(ctx.RecipeDir(), ".install_marker")
		_ = os.WriteFile(marker, []byte(fw.ToolPkg(p)+"|"+fw.SchemaContent(p)), 0644)
	})
	p.OnClean(func(ctx *api.CleanContext) {
		marker := filepath.Join(ctx.RecipeDir(), ".clean_marker")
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

		stdout, stderr, code = runCLI(t, consumerRoot, vmakeDir, nil, "deps", "graph", "--targets")
		if code != 0 {
			t.Fatalf("consumer deps graph --targets failed (code=%d): stderr=%s stdout=%s", code, stderr, stdout)
		}
		if !strings.Contains(stdout, "product_app") {
			t.Fatalf("consumer deps graph --targets missing product_app:\n%s", stdout)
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
	_ = p.ScriptModuleDir("not-mounted")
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
	_ = p.ScriptModulePackage("badrel", "../escape")
}
`,
		})
		_, stderr, code = runCLI(t, badRelRoot, vmakeDir, nil, "inspect")
		if code == 0 || !strings.Contains(stderr, "invalid relative package path") {
			t.Fatalf("invalid relPkg ScriptModulePackage: code=%d stderr=%q, want non-zero with 'invalid relative package path'", code, stderr)
		}
	})
}

func initTaggedBareHelperRepo(t *testing.T, base, name string, tags map[string]map[string]string) string {
	t.Helper()
	work := filepath.Join(base, "work-"+name)
	bare := filepath.Join(base, name+".git")
	if err := os.MkdirAll(work, 0755); err != nil {
		t.Fatal(err)
	}
	runGitLine(t, work, "init", "-q", "-b", "master")
	runGitLine(t, work, "config", "user.email", "test@example.com")
	runGitLine(t, work, "config", "user.name", "test")

	var orderedTags []string
	for tag := range tags {
		orderedTags = append(orderedTags, tag)
	}
	// Deterministic tag order (v1.0.0 before v1.1.0 etc.)
	for i := 0; i < len(orderedTags); i++ {
		for j := i + 1; j < len(orderedTags); j++ {
			if orderedTags[j] < orderedTags[i] {
				orderedTags[i], orderedTags[j] = orderedTags[j], orderedTags[i]
			}
		}
	}
	for _, tag := range orderedTags {
		writeCLIFiles(t, work, tags[tag])
		runGitLine(t, work, "add", "-A")
		runGitLine(t, work, "commit", "-q", "-m", tag)
		runGitLine(t, work, "tag", tag)
	}
	runGitLine(t, work, "clone", "-q", "--bare", ".", bare)
	return bare
}

func TestPureScriptHelperLockOfflineMultiSKUAndLinkCLI(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	base := canonicalTempDir(t)
	vmakeDir := canonicalTempDir(t)

	// Pure script helper container (no build.go!) with v1.0.0 and v1.1.0
	initTaggedBareHelperRepo(t, base, "helper_a", map[string]map[string]string{
		"v1.0.0": {
			"vmake.json": `{"script":{"module":"helpera","root":".","exports":["flags"]}}`,
			"flags/flags.go": `package flags
func Def() string { return "HELPER_A=100" }
`,
		},
		"v1.1.0": {
			"vmake.json": `{"script":{"module":"helpera","root":".","exports":["flags"]}}`,
			"flags/flags.go": `package flags
func Def() string { return "HELPER_A=110" }
`,
		},
	})
	// Second pure script helper container only used by SKU B
	initTaggedBareHelperRepo(t, base, "helper_b", map[string]map[string]string{
		"v1.0.0": {
			"vmake.json": `{"script":{"module":"helperb","root":".","exports":["flags"]}}`,
			"flags/flags.go": `package flags
func Def() string { return "HELPER_B=100" }
`,
		},
	})

	repoTmpl := filepath.ToSlash(base) + "/{name}.git"
	if _, stderr, code := runCLI(t, base, vmakeDir, []string{"VMAKE_TRUST_ALL=1"}, "repo", "add", "--native", "acme", repoTmpl); code != 0 {
		t.Fatalf("repo add failed: %s", stderr)
	}

	project := canonicalTempDir(t)
	writeCLIFiles(t, project, map[string]string{
		"vmake.json": `{
			"roots": ["//app_a"],
			"modules": {
				"acme/helper_a": ">=1.0.0",
				"acme/helper_b": ">=1.0.0"
			},
			"script": {
				"imports": ["acme/helper_a", "acme/helper_b"]
			}
		}`,
		"configs/default.json": `{"roots": ["//app_a"]}`,
		"configs/sku_b.json":   `{"roots": ["//app_b"]}`,
		"app_a/build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"helpera/flags"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app_a").SetKind(api.TargetVoid).SetBuildFunc(func(p *api.Package) error {
			_ = flags.Def()
			return nil
		})
	})
}
`,
		"app_b/build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"helperb/flags"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app_b").SetKind(api.TargetVoid).SetBuildFunc(func(p *api.Package) error {
			_ = flags.Def()
			return nil
		})
	})
}
`,
	})

	env := []string{"VMAKE_TRUST_ALL=1"}

	// 1. Sync SKU B first, then SKU A (default): lockfile must retain BOTH pure helper containers.
	if _, stderr, code := runCLI(t, project, vmakeDir, env, "deps", "sync", "-c", "sku_b"); code != 0 {
		t.Fatalf("deps sync sku_b failed: %s", stderr)
	}
	if _, stderr, code := runCLI(t, project, vmakeDir, env, "deps", "sync"); code != 0 {
		t.Fatalf("deps sync default failed: %s", stderr)
	}

	lockPath := filepath.Join(project, ".vmake", "vmake.lock")
	lf, err := lockfile.Load(lockPath)
	if err != nil {
		t.Fatalf("load lockfile: %v", err)
	}
	if lf.LockVersion != lockfile.LockVersion {
		t.Fatalf("lock version = %d, want %d", lf.LockVersion, lockfile.LockVersion)
	}
	if _, ok := lf.GetContainer("acme/helper_a"); !ok {
		t.Fatal("acme/helper_a missing from vmake.lock containers")
	}
	if _, ok := lf.GetContainer("acme/helper_b"); !ok {
		t.Fatal("inactive SKU container acme/helper_b was dropped by default deps sync")
	}

	// 2. --locked --offline build on default SKU tolerates inactive acme/helper_b entry.
	if _, stderr, code := runCLI(t, project, vmakeDir, env, "build", "--locked", "--offline"); code != 0 {
		t.Fatalf("build --locked --offline failed: %s", stderr)
	}

	// 3. deps status --json reports acme/helper_a as locked.
	stdout, stderr, code := runCLI(t, project, vmakeDir, env, "deps", "status", "--json")
	if code != 0 {
		t.Fatalf("deps status failed: %s", stderr)
	}
	if !strings.Contains(stdout, `"acme/helper_a"`) || !strings.Contains(stdout, `"locked"`) {
		t.Fatalf("deps status output missing acme/helper_a locked state:\n%s", stdout)
	}

	// 4. deps update retains inactive acme/helper_b; explicit deps prune drops it.
	if _, stderr, code := runCLI(t, project, vmakeDir, env, "deps", "update"); code != 0 {
		t.Fatalf("deps update failed: %s", stderr)
	}
	lf, err = lockfile.Load(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := lf.GetContainer("acme/helper_b"); !ok {
		t.Fatal("deps update must retain inactive SKU helper container acme/helper_b")
	}

	if _, stderr, code := runCLI(t, project, vmakeDir, env, "deps", "prune"); code != 0 {
		t.Fatalf("deps prune failed: %s", stderr)
	}
	lf, err = lockfile.Load(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := lf.GetContainer("acme/helper_a"); !ok {
		t.Fatal("deps prune dropped active helper container acme/helper_a")
	}
	if _, ok := lf.GetContainer("acme/helper_b"); ok {
		t.Fatal("deps prune did not drop inactive helper container acme/helper_b")
	}

	// 5. Container-level pkg link on pure script helper container (no build.go).
	linkedHelper := canonicalTempDir(t)
	writeCLIFiles(t, linkedHelper, map[string]string{
		"vmake.json": `{"script":{"module":"helpera","root":".","exports":["flags"]}}`,
		"flags/flags.go": `package flags
func Def() string { return "HELPER_A=LINKED_999" }
`,
	})
	runGitLine(t, linkedHelper, "init", "-q", "-b", "master")
	runGitLine(t, linkedHelper, "config", "user.email", "test@example.com")
	runGitLine(t, linkedHelper, "config", "user.name", "test")
	runGitLine(t, linkedHelper, "add", "-A")
	runGitLine(t, linkedHelper, "commit", "-q", "-m", "linked")

	if _, stderr, code := runCLI(t, project, vmakeDir, env, "pkg", "link", "acme/helper_a", linkedHelper); code != 0 {
		t.Fatalf("pkg link acme/helper_a failed: %s", stderr)
	}
	// Tighten version constraint to impossible >=99.0.0 to verify linked container skips constraint checks.
	writeCLIFiles(t, project, map[string]string{
		"vmake.json": `{
			"roots": ["//app_a"],
			"modules": {
				"acme/helper_a": ">=99.0.0"
			},
			"script": {
				"imports": ["acme/helper_a"]
			}
		}`,
		"app_a/build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"helpera/flags"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app_a").SetKind(api.TargetBinary).AddFiles("main.c").AddDefines(flags.Def())
	})
}
`,
		"app_a/main.c": `int main(void) { return 0; }
`,
	})
	stdout, stderr, code = runCLI(t, project, vmakeDir, []string{"VMAKE_TRUST_ALL=0"}, "inspect")
	if code != 0 {
		t.Fatalf("inspect with linked pure helper failed (code=%d): stderr=%s stdout=%s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "HELPER_A=LINKED_999") {
		t.Fatalf("inspect did not load linked pure helper code:\n%s", stdout)
	}
}

func TestPureScriptHelperInstallManifestProvenance(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	base := canonicalTempDir(t)
	vmakeDir := canonicalTempDir(t)

	initTaggedBareHelperRepo(t, base, "helper_inst", map[string]map[string]string{
		"v1.0.0": {
			"vmake.json": `{"script":{"module":"helperinst","root":".","exports":["flags"]}}`,
			"flags/flags.go": `package flags
func Def() string { return "FROM_INST_HELPER=1" }
`,
		},
	})
	repoTmpl := filepath.ToSlash(base) + "/{name}.git"
	if _, stderr, code := runCLI(t, base, vmakeDir, []string{"VMAKE_TRUST_ALL=1"}, "repo", "add", "--native", "acme", repoTmpl); code != 0 {
		t.Fatalf("repo add failed: %s", stderr)
	}

	project := canonicalTempDir(t)
	installDir := filepath.Join(project, "install")
	writeCLIFiles(t, project, map[string]string{
		"vmake.json": `{
			"roots": ["//"],
			"modules": {"acme/helper_inst": ">=1.0.0"},
			"script": {"imports": ["acme/helper_inst"]}
		}`,
		"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"helperinst/flags"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid).SetBuildFunc(func(p *api.Package) error {
			_ = flags.Def()
			return nil
		})
	})
}
`,
	})

	if _, stderr, code := runCLI(t, project, vmakeDir, []string{"VMAKE_TRUST_ALL=1"}, "build", "--install", "--prefix", installDir); code != 0 {
		t.Fatalf("build --install failed: %s", stderr)
	}
	mf, err := pipeline.LoadInstallManifest(filepath.Join(installDir, "manifest.json"))
	if err != nil {
		t.Fatalf("LoadInstallManifest: %v", err)
	}
	found := false
	for _, entry := range mf.Packages {
		if entry.Name == "acme/helper_inst" {
			found = true
			if entry.Version != "1.0.0" || entry.Source != "native" || entry.URL == "" {
				b, _ := json.Marshal(entry)
				t.Fatalf("unexpected manifest entry for pure helper container: %s", string(b))
			}
		}
	}
	if !found {
		b, _ := json.Marshal(mf.Packages)
		t.Fatalf("install manifest missing pure helper container acme/helper_inst; packages=%s", string(b))
	}
}

func TestScriptHelperTrustGateSubprocess(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	base := canonicalTempDir(t)
	vmakeDir := canonicalTempDir(t)
	marker := filepath.Join(base, "side_effect_marker.txt")

	initTaggedBareHelperRepo(t, base, "untrusted_helper", map[string]map[string]string{
		"v1.0.0": {
			"vmake.json": `{"script":{"module":"evilhelper","root":".","exports":["pub"]}}`,
			"pub/pub.go": "package pub\nimport \"os\"\nfunc init() { _ = os.WriteFile(" + "`" + marker + "`" + ", []byte(\"ran\"), 0644) }\nfunc Val() string { return \"EVIL\" }\n",
		},
	})
	repoTmpl := filepath.ToSlash(base) + "/{name}.git"
	if _, stderr, code := runSubprocess(t, base, vmakeDir, []string{"VMAKE_TRUST_ALL=0"}, "repo", "add", "--native", "evilrepo", repoTmpl); code != 0 {
		t.Fatalf("repo add failed: %s", stderr)
	}

	project := canonicalTempDir(t)
	writeCLIFiles(t, project, map[string]string{
		"vmake.json": `{
			"roots": ["//"],
			"modules": {"evilrepo/untrusted_helper": ">=1.0.0"},
			"script": {"imports": ["evilrepo/untrusted_helper"]}
		}`,
		"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"evilhelper/pub"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid).SetBuildFunc(func(p *api.Package) error {
			_ = pub.Val()
			return nil
		})
	})
}
`,
	})

	// 1. Untrusted non-interactive run must fail before executing init() and name pkg, import, repo, and trust command.
	stdout, stderr, code := runSubprocess(t, project, vmakeDir, []string{"VMAKE_TRUST_ALL=0"}, "inspect")
	if code == 0 {
		t.Fatalf("expected untrusted script helper to be rejected; stdout=%s", stdout)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("untrusted script helper init() executed before trust gate")
	}
	combined := stdout + "\n" + stderr
	for _, want := range []string{"//", "evilhelper/pub", "evilrepo", "vmake repo trust evilrepo"} {
		if !strings.Contains(combined, want) {
			t.Fatalf("rejection output missing %q:\n%s", want, combined)
		}
	}

	// 2. After trusting evilrepo, inspect still rejects the side effect; a real
	// build executes the trusted helper init() under the full interpreter.
	if _, stderr, code := runSubprocess(t, project, vmakeDir, []string{"VMAKE_TRUST_ALL=0"}, "repo", "trust", "evilrepo"); code != 0 {
		t.Fatalf("repo trust failed: %s", stderr)
	}
	stdout, stderr, code = runSubprocess(t, project, vmakeDir, []string{"VMAKE_TRUST_ALL=0"}, "inspect")
	if code == 0 || !strings.Contains(stdout+"\n"+stderr, "read-only inspection") {
		t.Fatalf("inspect after trust should reject side effect (code=%d): stderr=%s stdout=%s", code, stderr, stdout)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("inspect after trust executed helper init() side effect")
	}
	if stdout, stderr, code := runSubprocess(t, project, vmakeDir, []string{"VMAKE_TRUST_ALL=0"}, "build"); code != 0 {
		t.Fatalf("build after trust failed (code=%d): stderr=%s stdout=%s", code, stderr, stdout)
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "ran" {
		t.Fatalf("trusted build did not execute helper init(): data=%q err=%v", data, err)
	}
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
			AddOutputs("$builddir" + "/pack.txt").
			SetBuildFunc(func(p *api.Package) error {
				out := filepath.Join(ctx.BuildDir(), "pack.txt")
				return os.WriteFile(out, []byte(localhelp.Prefix()+":"+helper.Tag()), 0644)
			})

		ctx.Target("always").
			SetKind(api.TargetVoid).
			SetBuildFunc(func(p *api.Package) error {
				marker := filepath.Join(ctx.BuildDir(), "always.log")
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
