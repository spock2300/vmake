package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/spock2300/vmake/pkg/pipeline"
)

func hasHostCC() bool {
	for _, cc := range []string{"cc", "gcc", "clang"} {
		if _, err := exec.LookPath(cc); err == nil {
			return true
		}
	}
	return false
}

func writePureAddDepsMultiModuleProject(t *testing.T, root string) string {
	t.Helper()
	proj := filepath.Join(root, "pure_adddeps")

	writeExtensionFile(t, filepath.Join(proj, "vmake.json"), `{"roots":["//app","//mid","//leaf"]}`)
	writeExtensionFile(t, filepath.Join(proj, "app", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").
			SetKind(api.TargetBinary).
			AddFiles("main.c").
			AddDeps("//mid:core")
	})
}
`)
	writeExtensionFile(t, filepath.Join(proj, "app", "main.c"), `int mid_val(void);
int main(void) { return mid_val(); }
`)

	writeExtensionFile(t, filepath.Join(proj, "mid", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("core").
			SetKind(api.TargetStatic).
			AddFiles("mid.c").
			AddPublicIncludes("include").
			AddDeps("//leaf:util")
	})
}
`)
	writeExtensionFile(t, filepath.Join(proj, "mid", "include", "mid.h"), "int mid_val(void);\n")
	writeExtensionFile(t, filepath.Join(proj, "mid", "mid.c"), `#include "include/mid.h"
#include "leaf.h"
int mid_val(void) { return leaf_val(); }
`)

	writeExtensionFile(t, filepath.Join(proj, "leaf", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("util").
			SetKind(api.TargetStatic).
			AddFiles("leaf.c").
			AddPublicIncludes("include")
	})
}
`)
	writeExtensionFile(t, filepath.Join(proj, "leaf", "include", "leaf.h"), "int leaf_val(void);\n")
	writeExtensionFile(t, filepath.Join(proj, "leaf", "leaf.c"), `#include "include/leaf.h"
int leaf_val(void) { return 0; }
`)

	return proj
}

func writeRootedGraphProject(t *testing.T, root string) string {
	t.Helper()
	proj := filepath.Join(root, "ws")

	writeExtensionFile(t, filepath.Join(proj, "vmake.json"), `{"roots":["//app"]}`)
	writeExtensionFile(t, filepath.Join(proj, "app", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("use_fast").SetType(api.OptionBool).SetDefault(false)
	})
	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires("//mid")
		if ctx.When("use_fast", true) {
			ctx.AddRequires("//fast")
		}
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		t := ctx.Target("app").
			SetKind(api.TargetBinary).
			AddFiles("main.c").
			AddDeps("//mid")
		if ctx.When("use_fast", true) {
			t.AddDeps("//fast")
		}
	})
}
`)
	writeExtensionFile(t, filepath.Join(proj, "app", "main.c"), `int mid_val(void);
int main(void) { return mid_val(); }
`)

	writeExtensionFile(t, filepath.Join(proj, "mid", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires("//leaf")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("core").
			SetKind(api.TargetStatic).
			AddFiles("mid.c").
			AddPublicIncludes("include").
			AddDeps("//leaf:util")
	})
}
`)
	writeExtensionFile(t, filepath.Join(proj, "mid", "include", "mid.h"), "int mid_val(void);\n")
	writeExtensionFile(t, filepath.Join(proj, "mid", "mid.c"), `#include "include/mid.h"
#include "leaf.h"
int mid_val(void) { return leaf_val(); }
`)

	writeExtensionFile(t, filepath.Join(proj, "fast", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires("//leaf")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("accel").
			SetKind(api.TargetStatic).
			AddFiles("fast.c").
			AddDeps("//leaf:util")
	})
}
`)
	writeExtensionFile(t, filepath.Join(proj, "fast", "fast.c"), `#include "leaf.h"
int fast_val(void) { return leaf_val() + 1; }
`)

	writeExtensionFile(t, filepath.Join(proj, "leaf", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("util").
			SetKind(api.TargetStatic).
			AddFiles("leaf.c").
			AddPublicIncludes("include")
	})
}
`)
	writeExtensionFile(t, filepath.Join(proj, "leaf", "include", "leaf.h"), "int leaf_val(void);\n")
	writeExtensionFile(t, filepath.Join(proj, "leaf", "leaf.c"), `#include "include/leaf.h"
int leaf_val(void) { return 0; }
`)

	return proj
}

func TestDepsGraphFormatsAndUnifiedInspectQuery(t *testing.T) {
	pureProj := writePureAddDepsMultiModuleProject(t, t.TempDir())

	stdout, stderr, code := runInspectCommand(t, pureProj, "deps", "graph")
	if code != 0 || stderr != "" {
		t.Fatalf("deps graph exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	wantText := "//app //mid\n//mid //leaf\n"
	if stdout != wantText {
		t.Fatalf("deps graph =\n%s\nwant:\n%s", stdout, wantText)
	}

	stdout, stderr, code = runInspectCommand(t, pureProj, "deps", "graph", "--targets")
	if code != 0 || stderr != "" {
		t.Fatalf("deps graph --targets exit=%d stderr=%q", code, stderr)
	}
	wantTargetText := "//app:app //mid:core\n//mid:core //leaf:util\n"
	if stdout != wantTargetText {
		t.Fatalf("deps graph --targets =\n%s\nwant:\n%s", stdout, wantTargetText)
	}

	stdout, stderr, code = runInspectCommand(t, pureProj, "deps", "graph", "--format", "dot")
	if code != 0 || stderr != "" {
		t.Fatalf("deps graph --format dot exit=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "digraph vmake_deps {") || !strings.Contains(stdout, `"//app" -> "//mid";`) || !strings.Contains(stdout, `"//mid" -> "//leaf";`) {
		t.Fatalf("unexpected dot output:\n%s", stdout)
	}

	stdout, stderr, code = runInspectCommand(t, pureProj, "deps", "graph", "--format", "mermaid")
	if code != 0 || stderr != "" {
		t.Fatalf("deps graph --format mermaid exit=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "flowchart TD") || !strings.Contains(stdout, `["//app"]`) || !strings.Contains(stdout, "-->") {
		t.Fatalf("unexpected mermaid output:\n%s", stdout)
	}

	stdout, stderr, code = runInspectCommand(t, pureProj, "inspect")
	if code != 0 || stderr != "" {
		t.Fatalf("inspect exit=%d stderr=%q", code, stderr)
	}
	insp := decodeInspectEnvelope(t, stdout)
	if !slices.Equal(insp.Data.Roots, []string{"//app", "//mid", "//leaf"}) {
		t.Fatalf("inspect roots = %v, want [//app //mid //leaf]", insp.Data.Roots)
	}
	wantInspectGraph := [][2]string{{"//app", "//mid"}, {"//mid", "//leaf"}}
	if got := inspectEdgePairs(insp.Data.Graph); !slices.Equal(got, wantInspectGraph) {
		t.Fatalf("inspect graph = %v, want %v", got, wantInspectGraph)
	}
	appPkg := inspectPackageNamed(t, insp.Data, "//app")
	if !slices.Equal(appPkg.Deps, []string{"//mid"}) {
		t.Fatalf("inspect //app.Deps = %v, want [//mid]", appPkg.Deps)
	}

	stdout, stderr, code = runInspectCommand(t, pureProj, "inspect", "--no-targets")
	if code != 0 || stderr != "" {
		t.Fatalf("inspect --no-targets exit=%d stderr=%q", code, stderr)
	}
	inspNoTargets := decodeInspectEnvelope(t, stdout)
	if len(inspNoTargets.Data.Graph) != 0 {
		t.Fatalf("inspect --no-targets graph = %v, want empty", inspNoTargets.Data.Graph)
	}

	stdout, stderr, code = runInspectCommand(t, pureProj, "query")
	if code != 0 || stderr != "" {
		t.Fatalf("query exit=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "//app:app (binary)") || !strings.Contains(stdout, "└── //mid:core (static)") || !strings.Contains(stdout, "    └── //leaf:util (static)") {
		t.Fatalf("query did not render nested AddDeps tree:\n%s", stdout)
	}

	rootedProj := writeRootedGraphProject(t, t.TempDir())
	stdout, stderr, code = runInspectCommand(t, rootedProj, "deps", "graph", "--all", "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("deps graph --all --json exit=%d stderr=%q", code, stderr)
	}
	var env depsGraphEnvelope
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("decode deps graph json: %v\n%s", err, stdout)
	}
	if !slices.Contains(env.Packages, "//fast") {
		t.Fatalf("expected --all packages to include conditional //fast, got %v", env.Packages)
	}
	if !slices.Equal(env.Roots, []string{"//app"}) {
		t.Fatalf("expected roots=[//app], got %v", env.Roots)
	}
}

func TestDepsWhyPackageAndTarget(t *testing.T) {
	proj := writeRootedGraphProject(t, t.TempDir())

	stdout, stderr, code := runInspectCommand(t, proj, "deps", "why", "//leaf")
	if code != 0 || stderr != "" {
		t.Fatalf("deps why //leaf exit=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "# //leaf\n") || !strings.Contains(stdout, "//app\n") || !strings.Contains(stdout, "//mid (OnRequire, //app:app -> //mid:core)") || !strings.Contains(stdout, "//leaf (OnRequire, //mid:core -> //leaf:util)") {
		t.Fatalf("unexpected deps why //leaf output:\n%s", stdout)
	}

	stdout, stderr, code = runInspectCommand(t, proj, "deps", "why", "//leaf", "--all", "--json", "-s", "//app:use_fast=true")
	if code != 0 || stderr != "" {
		t.Fatalf("deps why --all --json exit=%d stderr=%q", code, stderr)
	}
	var whyEnv depsWhyEnvelope
	if err := json.Unmarshal([]byte(stdout), &whyEnv); err != nil {
		t.Fatalf("decode deps why json: %v\n%s", err, stdout)
	}
	if !whyEnv.Exists || !whyEnv.Needed || len(whyEnv.Paths) != 2 {
		t.Fatalf("expected 2 paths to //leaf when use_fast=true, got %+v", whyEnv)
	}

	stdout, stderr, code = runInspectCommand(t, proj, "deps", "why", "//leaf:util")
	if code != 0 || stderr != "" {
		t.Fatalf("deps why //leaf:util exit=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "# //leaf:util\n") || !strings.Contains(stdout, "//app:app\n") || !strings.Contains(stdout, "//mid:core") || !strings.Contains(stdout, "//leaf:util") {
		t.Fatalf("unexpected deps why //leaf:util output:\n%s", stdout)
	}

	stdout, stderr, code = runInspectCommand(t, proj, "deps", "why", "//app")
	if code != 0 || !strings.Contains(stdout, "//app (root)") {
		t.Fatalf("deps why //app exit=%d stdout=%q", code, stdout)
	}

	stdout, stderr, code = runInspectCommand(t, proj, "deps", "why", "//fast")
	if code != 0 || !strings.Contains(stdout, "not reachable") {
		t.Fatalf("deps why //fast exit=%d stdout=%q", code, stdout)
	}

	stdout, _, code = runInspectCommand(t, proj, "deps", "why", "//missing_pkg", "--json")
	if code == 0 {
		t.Fatalf("expected non-zero exit for //missing_pkg, stdout=%q", stdout)
	}
	var missingEnv depsWhyEnvelope
	if err := json.Unmarshal([]byte(stdout), &missingEnv); err != nil || missingEnv.Exists {
		t.Fatalf("unexpected missing json: err=%v env=%+v", err, missingEnv)
	}
}

func TestDepsCheckAndBuildEnforceGoRules(t *testing.T) {
	t.Run("healthy_project", func(t *testing.T) {
		proj := writeRootedGraphProject(t, t.TempDir())
		stdout, stderr, code := runInspectCommand(t, proj, "deps", "check")
		if code != 0 || stderr != "" || !strings.Contains(stdout, "Dependency graph OK") {
			t.Fatalf("deps check exit=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
		if hasHostCC() {
			_, buildStderr, buildCode := runInspectCommand(t, proj, "build")
			if buildCode != 0 {
				t.Fatalf("vmake build failed on healthy project: code=%d stderr=%s", buildCode, buildStderr)
			}
			stdout, stderr, code = runInspectCommand(t, proj, "deps", "check", "--json")
			if code != 0 || stderr != "" {
				t.Fatalf("post-build deps check exit=%d stderr=%q stdout=%q", code, stderr, stdout)
			}
			var checkEnv depsCheckEnvelope
			if err := json.Unmarshal([]byte(stdout), &checkEnv); err != nil || checkEnv.Status != "ok" || len(checkEnv.Issues) != 0 {
				t.Fatalf("unexpected post-build check json: err=%v env=%+v", err, checkEnv)
			}
		}
	})

	t.Run("onrequire_cycle", func(t *testing.T) {
		proj := filepath.Join(t.TempDir(), "cycle")
		writeExtensionFile(t, filepath.Join(proj, "vmake.json"), `{"roots":["//root"]}`)
		writeExtensionFile(t, filepath.Join(proj, "root", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) { ctx.AddRequires("//a") })
}
`)
		writeExtensionFile(t, filepath.Join(proj, "a", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) { ctx.AddRequires("//b") })
}
`)
		writeExtensionFile(t, filepath.Join(proj, "b", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) { ctx.AddRequires("//a") })
}
`)
		stdout, _, code := runInspectCommand(t, proj, "deps", "check", "--json")
		if code == 0 {
			t.Fatalf("expected non-zero exit for cycle, stdout=%s", stdout)
		}
		var env depsCheckEnvelope
		if err := json.Unmarshal([]byte(stdout), &env); err != nil {
			t.Fatalf("decode check json: %v\n%s", err, stdout)
		}
		if env.Status != "error" || len(env.Issues) != 1 || env.Issues[0].Kind != "package-cycle" || !strings.Contains(env.Issues[0].Message, "//a -> //b -> //a") || strings.Contains(env.Issues[0].Message, "//root -> //a") {
			t.Fatalf("expected minimal cycle //a -> //b -> //a, got %+v", env)
		}
	})

	t.Run("cross_package_reverse_target_cycle", func(t *testing.T) {
		proj := filepath.Join(t.TempDir(), "revcycle")
		writeExtensionFile(t, filepath.Join(proj, "vmake.json"), `{"roots":["//a","//b"]}`)
		writeExtensionFile(t, filepath.Join(proj, "a", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("a1").SetKind(api.TargetStatic).AddFiles("a1.c").AddDeps("//b:b1")
		ctx.Target("a2").SetKind(api.TargetStatic).AddFiles("a2.c")
	})
}
`)
		writeExtensionFile(t, filepath.Join(proj, "a", "a1.c"), "int a1(void){return 1;}\n")
		writeExtensionFile(t, filepath.Join(proj, "a", "a2.c"), "int a2(void){return 2;}\n")
		writeExtensionFile(t, filepath.Join(proj, "b", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("b1").SetKind(api.TargetStatic).AddFiles("b1.c")
		ctx.Target("b2").SetKind(api.TargetStatic).AddFiles("b2.c").AddDeps("//a:a2")
	})
}
`)
		writeExtensionFile(t, filepath.Join(proj, "b", "b1.c"), "int b1(void){return 1;}\n")
		writeExtensionFile(t, filepath.Join(proj, "b", "b2.c"), "int b2(void){return 2;}\n")

		stdout, _, code := runInspectCommand(t, proj, "deps", "check")
		if code == 0 || !strings.Contains(stdout, "[package-cycle]") || !strings.Contains(stdout, "//a -> //b -> //a") {
			t.Fatalf("expected cross-package reverse target cycle error, code=%d stdout=%q", code, stdout)
		}
	})

	t.Run("internal_visibility_violation", func(t *testing.T) {
		proj := filepath.Join(t.TempDir(), "intvis")
		writeExtensionFile(t, filepath.Join(proj, "vmake.json"), `{"roots":["//app","//sdk/internal/secret"]}`)
		writeExtensionFile(t, filepath.Join(proj, "app", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("main.c").AddDeps("//sdk/internal/secret")
	})
}
`)
		writeExtensionFile(t, filepath.Join(proj, "app", "main.c"), "int main(void){return 0;}\n")
		writeExtensionFile(t, filepath.Join(proj, "sdk", "internal", "secret", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("secret").SetKind(api.TargetStatic).AddFiles("s.c")
	})
}
`)
		writeExtensionFile(t, filepath.Join(proj, "sdk", "internal", "secret", "s.c"), "int s(void){return 0;}\n")

		stdout, _, code := runInspectCommand(t, proj, "deps", "check")
		if code == 0 || !strings.Contains(stdout, "[internal-visibility]") {
			t.Fatalf("expected internal visibility error, code=%d stdout=%q", code, stdout)
		}
	})

	t.Run("build_rejects_private_header_and_reverse_symbol", func(t *testing.T) {
		if !hasHostCC() {
			t.Skip("no host C compiler")
		}

		hdrProj := filepath.Join(t.TempDir(), "hdr")
		writeExtensionFile(t, filepath.Join(hdrProj, "vmake.json"), `{"roots":["//app","//lib"]}`)
		writeExtensionFile(t, filepath.Join(hdrProj, "app", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("main.c").AddDeps("//lib")
	})
}
`)
		writeExtensionFile(t, filepath.Join(hdrProj, "app", "main.c"), `#include "../lib/priv.h"
int main(void) { return PRIV_CONST; }
`)
		writeExtensionFile(t, filepath.Join(hdrProj, "lib", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("lib").SetKind(api.TargetStatic).AddFiles("lib.c").AddPublicIncludes("include")
	})
}
`)
		writeExtensionFile(t, filepath.Join(hdrProj, "lib", "include", "pub.h"), "int lib_fn(void);\n")
		writeExtensionFile(t, filepath.Join(hdrProj, "lib", "priv.h"), "#define PRIV_CONST 2\n")
		writeExtensionFile(t, filepath.Join(hdrProj, "lib", "lib.c"), "#include \"include/pub.h\"\nint lib_fn(void){return 0;}\n")

		_, stderr, code := runInspectCommand(t, hdrProj, "build")
		if code == 0 || !strings.Contains(stderr, "includes private header") {
			t.Fatalf("expected private header build failure, code=%d stderr=%q", code, stderr)
		}
	})
}

func TestDepsSubagentReviewRegressions(t *testing.T) {
	t.Run("noisy_stdout_and_no_gitignore_mutation", func(t *testing.T) {
		proj := filepath.Join(t.TempDir(), "noisy")
		writeExtensionFile(t, filepath.Join(proj, "vmake.json"), `{"roots":["//app"]}`)
		writeExtensionFile(t, filepath.Join(proj, "app", "build.go"), `package main

import (
	"fmt"
	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	fmt.Println("NOISY_MAIN")
	p.OnRequire(func(ctx *api.RequireContext) {
		fmt.Println("NOISY_REQUIRE")
		ctx.AddRequires("//mid")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		fmt.Println("NOISY_BUILD")
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("main.c").AddDeps("//mid")
	})
}
`)
		writeExtensionFile(t, filepath.Join(proj, "app", "main.c"), "int main(void){return 0;}\n")
		writeExtensionFile(t, filepath.Join(proj, "mid", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("mid").SetKind(api.TargetStatic).AddFiles("mid.c")
	})
}
`)
		writeExtensionFile(t, filepath.Join(proj, "mid", "mid.c"), "int mid(void){return 0;}\n")

		stdout, stderr, code := runInspectCommand(t, proj, "deps", "graph", "--json")
		if code != 0 || stderr != "" {
			t.Fatalf("deps graph --json exit=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
		var gEnv depsGraphEnvelope
		if err := json.Unmarshal([]byte(stdout), &gEnv); err != nil {
			t.Fatalf("noisy build.go broke deps graph --json: %v\n%s", err, stdout)
		}

		stdout, stderr, code = runInspectCommand(t, proj, "deps", "why", "//mid", "--json")
		if code != 0 || stderr != "" {
			t.Fatalf("deps why --json exit=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
		var wEnv depsWhyEnvelope
		if err := json.Unmarshal([]byte(stdout), &wEnv); err != nil {
			t.Fatalf("noisy build.go broke deps why --json: %v\n%s", err, stdout)
		}

		stdout, stderr, code = runInspectCommand(t, proj, "deps", "check", "--json")
		if code != 0 || stderr != "" {
			t.Fatalf("deps check --json exit=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
		var cEnv depsCheckEnvelope
		if err := json.Unmarshal([]byte(stdout), &cEnv); err != nil || cEnv.Status != "ok" {
			t.Fatalf("noisy build.go broke deps check --json: %v\n%s", err, stdout)
		}

		if _, err := os.Stat(filepath.Join(proj, ".gitignore")); !os.IsNotExist(err) {
			t.Fatalf("read-only deps commands must not create .gitignore, stat err=%v", err)
		}
	})

	t.Run("zero_target_public_umbrella_wrapping_internal", func(t *testing.T) {
		proj := filepath.Join(t.TempDir(), "umbrella")
		writeExtensionFile(t, filepath.Join(proj, "vmake.json"), `{"roots":["//app"]}`)
		writeExtensionFile(t, filepath.Join(proj, "app", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires("//sdk")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("main.c").AddDeps("//sdk")
	})
}
`)
		writeExtensionFile(t, filepath.Join(proj, "app", "main.c"), "int secret_fn(void);\nint main(void){return secret_fn();}\n")
		writeExtensionFile(t, filepath.Join(proj, "sdk", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires("//sdk/internal/secret")
	})
}
`)
		writeExtensionFile(t, filepath.Join(proj, "sdk", "internal", "secret", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("secret").SetKind(api.TargetStatic).AddFiles("s.c")
	})
}
`)
		writeExtensionFile(t, filepath.Join(proj, "sdk", "internal", "secret", "s.c"), "int secret_fn(void);\nint secret_fn(void){return 0;}\n")

		stdout, stderr, code := runInspectCommand(t, proj, "deps", "check")
		if code != 0 || stderr != "" {
			t.Fatalf("deps check rejected valid 0-target umbrella: code=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
		if hasHostCC() {
			_, bStderr, bCode := runInspectCommand(t, proj, "build")
			if bCode != 0 {
				t.Fatalf("build rejected valid 0-target umbrella: code=%d stderr=%q", bCode, bStderr)
			}
		}
	})

	t.Run("unmaterialized_explicit_target_and_missing_addrequires", func(t *testing.T) {
		proj := filepath.Join(t.TempDir(), "unmat")
		writeExtensionFile(t, filepath.Join(proj, "vmake.json"), `{"roots":["//app"]}`)
		writeExtensionFile(t, filepath.Join(proj, "app", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires("//ext")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("main.c").AddDeps("//ext:extlib")
	})
}
`)
		writeExtensionFile(t, filepath.Join(proj, "app", "main.c"), "int main(void){return 0;}\n")
		writeExtensionFile(t, filepath.Join(proj, "ext", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.SetGit("https://example.invalid/ext.git")
	p.AddVersion("1.0.0", "v1.0.0")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("extlib").SetKind(api.TargetStatic).AddFiles("ext.c")
	})
}
`)

		stdout, stderr, code := runInspectCommand(t, proj, "deps", "check")
		if code != 0 || stderr != "" {
			t.Fatalf("deps check failed on unmaterialized SetGit explicit target: code=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
		stdout, _, code = runInspectCommand(t, proj, "deps", "why", "//ext:extlib", "--json")
		if code == 0 || !strings.Contains(stdout, "not materialized") {
			t.Fatalf("expected unmaterialized reason for //ext:extlib, code=%d stdout=%q", code, stdout)
		}

		missingReq := filepath.Join(t.TempDir(), "missing_req")
		writeExtensionFile(t, filepath.Join(missingReq, "vmake.json"), `{"roots":["//app"]}`)
		writeExtensionFile(t, filepath.Join(missingReq, "app", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("main.c").AddDeps("//sdk/internal/secret")
	})
}
`)
		writeExtensionFile(t, filepath.Join(missingReq, "app", "main.c"), "int main(void){return 0;}\n")
		writeExtensionFile(t, filepath.Join(missingReq, "sdk", "internal", "secret", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("secret").SetKind(api.TargetStatic).AddFiles("s.c")
	})
}
`)
		writeExtensionFile(t, filepath.Join(missingReq, "sdk", "internal", "secret", "s.c"), "int s(void){return 0;}\n")

		stdout, _, code = runInspectCommand(t, missingReq, "deps", "check")
		if code == 0 || !strings.Contains(stdout, "[internal-visibility]") || !strings.Contains(stdout, "[missing-dependency]") {
			t.Fatalf("expected both internal-visibility and missing-dependency, code=%d stdout=%q", code, stdout)
		}
	})

	t.Run("flag_conflicts_and_exit_codes", func(t *testing.T) {
		proj := writeRootedGraphProject(t, t.TempDir())

		for _, args := range [][]string{
			{"deps", "graph", "--json", "--targets"},
			{"deps", "graph", "--json", "--format", "dot"},
			{"deps", "graph", "-s", "unknown_opt=1"},
			{"deps", "why", "//app", "-s", "unknown_opt=1"},
			{"deps", "check", "-s", "unknown_opt=1"},
		} {
			_, _, code := runInspectCommand(t, proj, args...)
			if code != 2 {
				t.Fatalf("args %v exit=%d, want 2", args, code)
			}
		}

		stdout, _, code := runInspectCommand(t, proj, "deps", "why", "//app:", "--json")
		if code == 0 || !strings.Contains(stdout, "invalid target reference") {
			t.Fatalf("expected invalid target reference for '//app:', code=%d stdout=%q", code, stdout)
		}
	})

	t.Run("unwired_intermediate_userequires_diamond", func(t *testing.T) {
		proj := filepath.Join(t.TempDir(), "diamond")
		writeExtensionFile(t, filepath.Join(proj, "vmake.json"), `{"roots":["//app"]}`)
		writeExtensionFile(t, filepath.Join(proj, "app", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires("//mid")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("main.c").UseRequires()
	})
}
`)
		writeExtensionFile(t, filepath.Join(proj, "app", "main.c"), "int main(void){return 0;}\n")
		writeExtensionFile(t, filepath.Join(proj, "mid", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires("//leaf")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("mid").SetKind(api.TargetStatic).AddFiles("mid.c")
	})
}
`)
		writeExtensionFile(t, filepath.Join(proj, "mid", "mid.c"), "int mid(void){return 0;}\n")
		writeExtensionFile(t, filepath.Join(proj, "leaf", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("leaf").SetKind(api.TargetStatic).AddFiles("leaf.c")
	})
}
`)
		writeExtensionFile(t, filepath.Join(proj, "leaf", "leaf.c"), "int leaf(void){return 0;}\n")

		stdout, stderr, code := runInspectCommand(t, proj, "deps", "why", "//leaf:leaf", "--json")
		if code != 0 || stderr != "" {
			t.Fatalf("deps why //leaf:leaf exit=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
		var env depsWhyEnvelope
		if err := json.Unmarshal([]byte(stdout), &env); err != nil || len(env.Steps) == 0 {
			t.Fatalf("expected reachable path to //leaf:leaf via UseRequires, got err=%v env=%+v", err, env)
		}
	})
}

// inspectEdgePairs projects edges to their endpoints so tests can compare them
// without depending on the optional kinds/via fields.
func inspectEdgePairs(edges []inspectEdge) [][2]string {
	out := make([][2]string, 0, len(edges))
	for _, edge := range edges {
		out = append(out, [2]string{edge.From, edge.To})
	}
	return out
}

// Declaring every package with --all is not a reason to report a package that
// rejects the current configuration; only the active set is the caller's build.
func TestWarnTargetDeclareIssuesFollowsActiveSet(t *testing.T) {
	facts := pipeline.GraphFacts{
		Needed: pipeline.NeededSet{"//app": true},
		Issues: []pipeline.GraphIssue{
			{Kind: "target-declare", Package: "//app", Message: "boom-needed"},
			{Kind: "target-declare", Package: "//extra", Message: "boom-unneeded"},
			{Kind: "missing-dependency", Package: "//app", Message: "other-kind"},
		},
	}
	var buf bytes.Buffer
	warnTargetDeclareIssues(&buf, "", facts)
	got := buf.String()
	if !strings.Contains(got, "boom-needed") {
		t.Fatalf("needed package failure not reported: %q", got)
	}
	for _, unwanted := range []string{"boom-unneeded", "other-kind"} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("unexpected warning %q in %q", unwanted, got)
		}
	}
}

func TestDepsWhyCompletionUsesSharedPreamble(t *testing.T) {
	project := writeRootedGraphProject(t, canonicalTempDir(t))
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(project); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(previous)
	t.Setenv("VMAKE_CACHE", canonicalTempDir(t))
	t.Setenv("VMAKE_TRUST_ALL", "1")
	vmakeDir = canonicalTempDir(t)

	app, _, _ := newTestApp(runEnv{VmakeDir: vmakeDir})
	cmd, _, err := app.root.Find([]string{"deps", "why"})
	if err != nil {
		t.Fatal(err)
	}
	packages, directive := app.completeDepsWhyArg(cmd, nil, "")
	if directive != cobra.ShellCompDirectiveNoFileComp || len(packages) == 0 {
		t.Fatalf("package completion = %v / %v", packages, directive)
	}
	targets, _ := app.completeDepsWhyArg(cmd, nil, "//app:")
	found := false
	for _, candidate := range targets {
		if strings.Contains(candidate, ":") {
			found = true
		}
	}
	if !found {
		t.Fatalf("target completion produced no pkg:target entries: %v", targets)
	}
}

func TestDepsStatusUsagesGraphAndWhyContainer(t *testing.T) {
	root := canonicalTempDir(t)
	project := filepath.Join(root, "proj")
	vmakeDir := canonicalTempDir(t)

	writeCLIFiles(t, project, map[string]string{
		"mods/sdkc/vmake.json": `{
			"script": {
				"module": "sdkc",
				"root": ".",
				"exports": ["."]
			}
		}`,
		"mods/sdkc/root.go": `package sdkc
func Tag() string { return "C" }
`,
		"mods/sdkb/vmake.json": `{
			"modules": {
				"acme/sdkc": {"path": "../sdkc"}
			},
			"script": {
				"module": "sdkb",
				"root": ".",
				"exports": ["pub"],
				"imports": ["acme/sdkc"]
			},
			"exports": {
				"lib": "//lib"
			}
		}`,
		"mods/sdkb/pub/pub.go": `package pub
import "sdkc"
func Name() string { return "B_" + sdkc.Tag() }
`,
		"mods/sdkb/lib/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("lib").SetKind(api.TargetStatic).AddFiles("lib.c")
	})
}
`,
		"mods/sdkb/lib/lib.c": `int b_lib(void) { return 1; }
`,
		"vmake.json": `{
			"roots": ["//"],
			"modules": {
				"acme/sdkb": {"path": "./mods/sdkb"}
			},
			"script": {
				"imports": ["acme/sdkb"]
			}
		}`,
		"src/main.c": `int main(void) { return 0; }
`,
		"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"sdkb/pub"
)
func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires("acme/sdkb/lib")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").
			SetKind(api.TargetBinary).
			AddFiles("src/main.c").
			AddDefines("TAG=" + pub.Name()).
			AddDeps("acme/sdkb/lib:lib")
	})
}
`,
	})

	// 1. deps status --json includes usages on containers; table keeps existing columns.
	statusJSON, stderr, code := runCLI(t, project, vmakeDir, []string{"VMAKE_TRUST_ALL=1"}, "deps", "status", "--json")
	if code != 0 {
		t.Fatalf("deps status --json failed (code=%d): stderr=%s stdout=%s", code, stderr, statusJSON)
	}
	var statusEnv depsStatusEnvelope
	if err := json.Unmarshal([]byte(statusJSON), &statusEnv); err != nil {
		t.Fatalf("unmarshal deps status json: %v\n%s", err, statusJSON)
	}
	byName := make(map[string]pipeline.DepPackageStatus)
	for _, p := range statusEnv.Packages {
		byName[p.Name] = p
	}
	if !slices.Equal(byName["acme/sdkb"].Usages, []string{"packages", "scripts"}) {
		t.Errorf("acme/sdkb usages = %v, want [packages scripts]", byName["acme/sdkb"].Usages)
	}
	if !slices.Equal(byName["acme/sdkc"].Usages, []string{"scripts"}) {
		t.Errorf("acme/sdkc usages = %v, want [scripts]", byName["acme/sdkc"].Usages)
	}

	statusTable, stderr, code := runCLI(t, project, vmakeDir, []string{"VMAKE_TRUST_ALL=1"}, "deps", "status")
	if code != 0 {
		t.Fatalf("deps status table failed (code=%d): stderr=%s", code, stderr)
	}
	var headerLine string
	for _, line := range strings.Split(statusTable, "\n") {
		if strings.HasPrefix(line, "SECTION") {
			headerLine = line
			break
		}
	}
	if headerLine == "" {
		t.Fatalf("deps status table missing SECTION header:\n%s", statusTable)
	}
	for _, col := range []string{"SECTION", "NAME", "SOURCE", "VERSION", "COMMIT", "PINNED", "TREE", "STATE"} {
		if !strings.Contains(headerLine, col) {
			t.Errorf("deps status header missing %s: %q", col, headerLine)
		}
	}
	if strings.Contains(headerLine, "USAGES") {
		t.Errorf("deps status human table should not add new columns: %q", headerLine)
	}

	// 2. deps graph stays pure package/target DAG (no pure-script container node acme/sdkc).
	graphJSON, stderr, code := runCLI(t, project, vmakeDir, []string{"VMAKE_TRUST_ALL=1"}, "deps", "graph", "--json")
	if code != 0 {
		t.Fatalf("deps graph --json failed (code=%d): stderr=%s", code, stderr)
	}
	var graphEnv depsGraphEnvelope
	if err := json.Unmarshal([]byte(graphJSON), &graphEnv); err != nil {
		t.Fatalf("unmarshal deps graph json: %v", err)
	}
	if slices.Contains(graphEnv.Packages, "acme/sdkc") || slices.Contains(graphEnv.Packages, "acme/sdkb") {
		t.Errorf("deps graph must not mix container nodes into packages: %v", graphEnv.Packages)
	}

	// 3. deps why <container> explains container-level provenance including script.imports.
	whyJSON, stderr, code := runCLI(t, project, vmakeDir, []string{"VMAKE_TRUST_ALL=1"}, "deps", "why", "acme/sdkc", "--json")
	if code != 0 {
		t.Fatalf("deps why acme/sdkc --json failed (code=%d): stderr=%s stdout=%s", code, stderr, whyJSON)
	}
	var whyEnv depsWhyEnvelope
	if err := json.Unmarshal([]byte(whyJSON), &whyEnv); err != nil {
		t.Fatalf("unmarshal deps why json: %v\n%s", err, whyJSON)
	}
	if whyEnv.Kind != "container" || !whyEnv.Exists || !whyEnv.Needed {
		t.Fatalf("deps why acme/sdkc = %+v, want kind=container exists=true needed=true", whyEnv)
	}
	if len(whyEnv.Paths) == 0 || len(whyEnv.Steps) == 0 {
		t.Fatalf("deps why acme/sdkc expected non-empty paths/steps, got %+v", whyEnv)
	}
	lastPath := whyEnv.Paths[0]
	if lastPath[len(lastPath)-1] != "acme/sdkc" {
		t.Errorf("deps why acme/sdkc path = %v, want ending at acme/sdkc", lastPath)
	}
	foundScriptImport := false
	for _, step := range whyEnv.Steps[0] {
		for _, v := range step.Via {
			if strings.Contains(v, "script.imports") {
				foundScriptImport = true
			}
		}
	}
	if !foundScriptImport {
		t.Errorf("deps why acme/sdkc steps missing script.imports annotation: %+v", whyEnv.Steps)
	}

	whyText, stderr, code := runCLI(t, project, vmakeDir, []string{"VMAKE_TRUST_ALL=1"}, "deps", "why", "acme/sdkc")
	if code != 0 {
		t.Fatalf("deps why acme/sdkc text failed (code=%d): stderr=%s", code, stderr)
	}
	if !strings.Contains(whyText, "acme/sdkc") || !strings.Contains(whyText, "script.imports") {
		t.Errorf("deps why acme/sdkc text output unexpected:\n%s", whyText)
	}

	// Verify dual-use container acme/sdkb also works via deps why.
	whyDualJSON, stderr, code := runCLI(t, project, vmakeDir, []string{"VMAKE_TRUST_ALL=1"}, "deps", "why", "acme/sdkb", "--json")
	if code != 0 {
		t.Fatalf("deps why acme/sdkb --json failed (code=%d): stderr=%s stdout=%s", code, stderr, whyDualJSON)
	}
	var whyDualEnv depsWhyEnvelope
	if err := json.Unmarshal([]byte(whyDualJSON), &whyDualEnv); err != nil {
		t.Fatalf("unmarshal deps why dual json: %v", err)
	}
	if whyDualEnv.Kind != "container" || !whyDualEnv.Exists || !whyDualEnv.Needed {
		t.Fatalf("deps why acme/sdkb = %+v, want kind=container exists=true needed=true", whyDualEnv)
	}
}

// The why probe declares a package the graph did not need. Its failure is a
// project-model conclusion, so `--json` must report it instead of leaving it in
// a graph nobody reads after the query.
func TestDepsWhyJSONReportsProbeDeclarationIssue(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "ws")
	writeExtensionFile(t, filepath.Join(proj, "vmake.json"), `{"roots":["//app"]}`)
	writeExtensionFile(t, filepath.Join(proj, "app", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("use_fast").SetType(api.OptionBool).SetDefault(false)
	})
	p.OnRequire(func(ctx *api.RequireContext) {
		if ctx.When("use_fast", true) {
			ctx.AddRequires("//fast")
		}
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid)
	})
}
`)
	writeExtensionFile(t, filepath.Join(proj, "fast", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		panic("fast exploded")
	})
}
`)

	stdout, _, code := runInspectCommand(t, proj, "deps", "why", "//fast:f", "--json")
	if code == 0 {
		t.Fatalf("deps why //fast:f exit = 0, want a failure")
	}
	var env depsWhyEnvelope
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("decode deps why json: %v\n%s", err, stdout)
	}
	if env.Exists {
		t.Fatalf("query exists = true, want false: %+v", env)
	}
	if len(env.Issues) != 1 {
		t.Fatalf("issues = %+v, want the probe declaration issue", env.Issues)
	}
	issue := env.Issues[0]
	if issue.Kind != "target-declare" || issue.Package != "//fast" || issue.Target != "//fast:f" {
		t.Fatalf("issue = %+v, want target-declare for //fast:f", issue)
	}
	if !strings.Contains(issue.Message, "fast exploded") {
		t.Fatalf("issue message = %q, want the script error", issue.Message)
	}
}
