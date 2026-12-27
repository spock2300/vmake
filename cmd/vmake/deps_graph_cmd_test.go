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
	p.AddRequires("//mid")
	p.AddRequiresIf(api.Enabled("use_fast"), "//fast")
	p.OnBuild(func(ctx *api.BuildContext) {
		t := ctx.Target("app").
			SetKind(api.TargetBinary).
			AddFiles("main.c").
			AddDeps("//mid")
		if ctx.Bool("use_fast") {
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
	p.AddRequires("//leaf")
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
	p.AddRequires("//leaf")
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

	stdout, stderr, code = runInspectCommand(t, pureProj, "deps", "graph", "--targets")
	if code != 0 || stderr != "" {
		t.Fatalf("deps graph --targets exit=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "//app:app") || !strings.Contains(stdout, "//mid:core") || !strings.Contains(stdout, "//leaf:util") {
		t.Fatalf("deps graph --targets did not render nested AddDeps:\n%s", stdout)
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
	p.AddRequires("//a")
}
`)
		writeExtensionFile(t, filepath.Join(proj, "a", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//b")
}
`)
		writeExtensionFile(t, filepath.Join(proj, "b", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//a")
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
	fmt.Println("NOISY_REQUIRE")
		p.AddRequires("//mid")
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
	p.AddRequires("//sdk")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("main.c").AddDeps("//sdk")
	})
}
`)
		writeExtensionFile(t, filepath.Join(proj, "app", "main.c"), "int secret_fn(void);\nint main(void){return secret_fn();}\n")
		writeExtensionFile(t, filepath.Join(proj, "sdk", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("//sdk/internal/secret")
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
	p.AddRequires("//ext")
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
			{"deps", "check", "-s", "unknown_opt=1"},
		} {
			_, _, code := runInspectCommand(t, proj, args...)
			if code != 2 {
				t.Fatalf("args %v exit=%d, want 2", args, code)
			}
		}
	})

	t.Run("unwired_intermediate_userequires_diamond", func(t *testing.T) {
		proj := filepath.Join(t.TempDir(), "diamond")
		writeExtensionFile(t, filepath.Join(proj, "vmake.json"), `{"roots":["//app"]}`)
		writeExtensionFile(t, filepath.Join(proj, "app", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("//mid")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("main.c").UseRequires()
	})
}
`)
		writeExtensionFile(t, filepath.Join(proj, "app", "main.c"), "int main(void){return 0;}\n")
		writeExtensionFile(t, filepath.Join(proj, "mid", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("//leaf")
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

		stdout, stderr, code := runInspectCommand(t, proj, "deps", "graph", "--json")
		if code != 0 || stderr != "" {
			t.Fatalf("deps graph --json exit=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
		var env depsGraphEnvelope
		if err := json.Unmarshal([]byte(stdout), &env); err != nil || !slices.Contains(env.Targets, "//leaf:leaf") {
			t.Fatalf("expected //leaf:leaf in deps graph targets via UseRequires, got err=%v env=%+v", err, env)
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

func TestDepsStatusUsagesAndGraphContainer(t *testing.T) {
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
	p.AddRequires("acme/sdkb/lib")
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

	// 3. inspect --no-targets exposes container usages for script.imports and dual-use containers.
	inspJSON, stderr, code := runCLI(t, project, vmakeDir, []string{"VMAKE_TRUST_ALL=1"}, "inspect", "--no-targets")
	if code != 0 {
		t.Fatalf("inspect --no-targets failed (code=%d): stderr=%s stdout=%s", code, stderr, inspJSON)
	}
	inspEnv := decodeInspectEnvelope(t, inspJSON)
	usagesByID := make(map[string][]string)
	for _, c := range inspEnv.Data.Containers {
		usagesByID[c.ID] = c.Usages
	}
	if !slices.Contains(usagesByID["acme/sdkc"], "scripts") {
		t.Errorf("inspect containers[acme/sdkc] usages = %v, want scripts", usagesByID["acme/sdkc"])
	}
	if !slices.Contains(usagesByID["acme/sdkb"], "packages") || !slices.Contains(usagesByID["acme/sdkb"], "scripts") {
		t.Errorf("inspect containers[acme/sdkb] usages = %v, want packages+scripts", usagesByID["acme/sdkb"])
	}
}

func TestDepsCheckExplicitStagingDir(t *testing.T) {
	dir := canonicalTempDir(t)
	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//app"]}`,
		"lib/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.SetStagingDir(ctx.RecipePath("custom"))
		ctx.Target("lib").SetKind(api.TargetVoid)
	})
}`,
		"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//lib")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetStatic).AddFiles("app.c").AddDeps("//lib:lib")
	})
}`,
		"lib/custom/include/pub.h": "",
		"lib/custom/private.h":     "",
	})
	for _, tc := range []struct {
		header string
		public bool
	}{
		{"include/pub.h", true},
		{"private.h", false},
	} {
		t.Run(tc.header, func(t *testing.T) {
			writeCLIFiles(t, dir, map[string]string{"app/app.c": "#include \"../lib/custom/" + tc.header + "\"\n"})
			stdout, stderr, code := runInspectCommand(t, dir, "deps", "check", "--json")
			var env depsCheckEnvelope
			if err := json.Unmarshal([]byte(stdout), &env); err != nil {
				t.Fatalf("decode deps check: %v\n%s\n%s", err, stdout, stderr)
			}
			if tc.public {
				if code != 0 || env.Status != "ok" || len(env.Issues) != 0 {
					t.Fatalf("expected public staging header, exit %d: %+v", code, env)
				}
				return
			}
			if code == 0 || len(env.Issues) != 1 || env.Issues[0].Kind != "header-boundary" ||
				!strings.Contains(env.Issues[0].Message, "private header inclusion") || !strings.Contains(env.Issues[0].Message, "//app:app") {
				t.Fatalf("expected one private header violation, exit %d: %+v", code, env)
			}
		})
	}
}

func inspectProjectBuildDirs(t *testing.T, projectDir string, names ...string) map[string]string {
	t.Helper()
	stdout, stderr, code := runInspectCommand(t, projectDir, "inspect")
	if code != 0 {
		t.Fatalf("inspect exit %d: %s\n%s", code, stdout, stderr)
	}
	doc := decodeInspectEnvelope(t, stdout)
	if doc.Status != "ok" || doc.Data == nil {
		t.Fatalf("inspect status=%q data=%v: %s", doc.Status, doc.Data != nil, stdout)
	}
	dirs := make(map[string]string, len(names))
	for _, name := range names {
		pkg := inspectPackageNamed(t, doc.Data, name)
		if pkg.BuildDir == "" {
			t.Fatalf("inspect package %s has no buildDir: %s", name, stdout)
		}
		rel, err := filepath.Rel(projectDir, pkg.BuildDir)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			t.Fatalf("package %s buildDir %q is outside %s: %v", name, pkg.BuildDir, projectDir, err)
		}
		dirs[name] = filepath.ToSlash(rel)
	}
	return dirs
}

func TestDepsCheckExplicitStagingDirRelativeAndDepfile(t *testing.T) {
	dir := canonicalTempDir(t)
	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//app"]}`,
		"lib/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.SetStagingDir("staging")
		ctx.Target("lib").SetKind(api.TargetVoid)
	})
}`,
		"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//lib")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetStatic).AddFiles("app.c").AddDeps("//lib:lib")
	})
}`,
	})
	dirs := inspectProjectBuildDirs(t, dir, "//lib", "//app")
	stagingRel := filepath.ToSlash(filepath.Join(dirs["//lib"], "staging"))
	writeCLIFiles(t, dir, map[string]string{
		stagingRel + "/include/pub.h": "",
		stagingRel + "/private.h":     "",
	})
	sourceFor := func(header string) string {
		return "#include \"../" + stagingRel + "/" + header + "\"\n"
	}
	for _, tc := range []struct {
		header string
		public bool
	}{
		{"include/pub.h", true},
		{"private.h", false},
	} {
		t.Run(tc.header, func(t *testing.T) {
			writeCLIFiles(t, dir, map[string]string{"app/app.c": sourceFor(tc.header)})
			stdout, stderr, code := runInspectCommand(t, dir, "deps", "check", "--json")
			var env depsCheckEnvelope
			if err := json.Unmarshal([]byte(stdout), &env); err != nil {
				t.Fatalf("decode deps check: %v\n%s\n%s", err, stdout, stderr)
			}
			if tc.public {
				if code != 0 || env.Status != "ok" || len(env.Issues) != 0 {
					t.Fatalf("expected public relative staging header, exit %d: %+v", code, env)
				}
				return
			}
			if code == 0 || len(env.Issues) != 1 || env.Issues[0].Kind != "header-boundary" ||
				!strings.Contains(env.Issues[0].Message, "private header inclusion") || !strings.Contains(env.Issues[0].Message, "//app:app") {
				t.Fatalf("expected one private header violation, exit %d: %+v", code, env)
			}
		})
	}

	t.Run("depfile", func(t *testing.T) {
		if !hasHostCC() {
			t.Skip("no host C compiler; static fallback above covers relative staging")
		}
		writeCLIFiles(t, dir, map[string]string{"app/app.c": sourceFor("include/pub.h")})
		stdout, stderr, code := runInspectCommand(t, dir, "build")
		if code != 0 {
			t.Fatalf("build with public staging header failed, exit %d: %s\n%s", code, stdout, stderr)
		}
		appBuildDir := filepath.Join(dir, filepath.FromSlash(dirs["//app"]))
		depFiles, err := filepath.Glob(filepath.Join(appBuildDir, "object", "*", "*.d"))
		if err != nil || len(depFiles) != 1 {
			t.Fatalf("expected one compiler .d under %s, got %v (err=%v)", appBuildDir, depFiles, err)
		}
		// The .d lists only the public header. Switching app.c to a private include
		// must still pass only if deps check consumes the .d instead of static #include.
		writeCLIFiles(t, dir, map[string]string{"app/app.c": sourceFor("private.h")})
		stdout, stderr, code = runInspectCommand(t, dir, "deps", "check", "--json")
		var env depsCheckEnvelope
		if err := json.Unmarshal([]byte(stdout), &env); err != nil {
			t.Fatalf("decode deps check after build: %v\n%s\n%s", err, stdout, stderr)
		}
		if code != 0 || env.Status != "ok" || len(env.Issues) != 0 {
			t.Fatalf("expected .d-backed public staging header, exit %d: %+v", code, env)
		}
		privateAbs := filepath.Join(dir, filepath.FromSlash(stagingRel), "private.h")
		srcAbs := filepath.Join(dir, "app", "app.c")
		if err := os.WriteFile(depFiles[0], []byte("app.o: "+srcAbs+" "+privateAbs+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
		stdout, stderr, code = runInspectCommand(t, dir, "deps", "check", "--json")
		if err := json.Unmarshal([]byte(stdout), &env); err != nil {
			t.Fatalf("decode deps check after .d update: %v\n%s\n%s", err, stdout, stderr)
		}
		if code == 0 || len(env.Issues) != 1 || env.Issues[0].Kind != "header-boundary" ||
			!strings.Contains(env.Issues[0].Message, "private header inclusion") || !strings.Contains(env.Issues[0].Message, "//app:app") {
			t.Fatalf("expected one private header violation from .d, exit %d: %+v", code, env)
		}
	})
}

func TestDepsCheckExplicitStagingDirNotDirectDep(t *testing.T) {
	libScript := `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.SetStagingDir(ctx.RecipePath("custom"))
		ctx.Target("lib").SetKind(api.TargetVoid)
	})
}`
	t.Run("transitive", func(t *testing.T) {
		dir := canonicalTempDir(t)
		writeCLIFiles(t, dir, map[string]string{
			"vmake.json":               `{"roots":["//app"]}`,
			"lib/build.go":             libScript,
			"lib/custom/include/pub.h": "",
			"mid/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//lib")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("mid").SetKind(api.TargetStatic).AddFiles("mid.c").AddDeps("//lib:lib")
	})
}`,
			"mid/mid.c": "int mid(void) { return 0; }\n",
			"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//mid")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetStatic).AddFiles("app.c").AddDeps("//mid:mid")
	})
}`,
			"app/app.c": "#include \"../lib/custom/include/pub.h\"\n",
		})
		stdout, stderr, code := runInspectCommand(t, dir, "deps", "check", "--json")
		var env depsCheckEnvelope
		if err := json.Unmarshal([]byte(stdout), &env); err != nil {
			t.Fatalf("decode deps check: %v\n%s\n%s", err, stdout, stderr)
		}
		if code == 0 || len(env.Issues) != 1 || env.Issues[0].Kind != "header-boundary" ||
			!strings.Contains(env.Issues[0].Message, "transitive header inclusion") ||
			!strings.Contains(env.Issues[0].Message, "//lib") || !strings.Contains(env.Issues[0].Message, "//app:app") {
			t.Fatalf("expected transitive staging header rejection, exit %d: %+v", code, env)
		}
	})
	t.Run("undeclared", func(t *testing.T) {
		dir := canonicalTempDir(t)
		writeCLIFiles(t, dir, map[string]string{
			"vmake.json":               `{"roots":["//app","//lib"]}`,
			"lib/build.go":             libScript,
			"lib/custom/include/pub.h": "",
			"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetStatic).AddFiles("app.c")
	})
}`,
			"app/app.c": "#include \"../lib/custom/include/pub.h\"\n",
		})
		stdout, stderr, code := runInspectCommand(t, dir, "deps", "check", "--json")
		var env depsCheckEnvelope
		if err := json.Unmarshal([]byte(stdout), &env); err != nil {
			t.Fatalf("decode deps check: %v\n%s\n%s", err, stdout, stderr)
		}
		if code == 0 || len(env.Issues) != 1 || env.Issues[0].Kind != "header-boundary" ||
			!strings.Contains(env.Issues[0].Message, "undeclared header dependency") ||
			!strings.Contains(env.Issues[0].Message, "//lib") || !strings.Contains(env.Issues[0].Message, "//app:app") {
			t.Fatalf("expected undeclared staging header rejection, exit %d: %+v", code, env)
		}
	})
}

func TestDepsCheckDefaultStagingDirRemainsPrivate(t *testing.T) {
	dir := canonicalTempDir(t)
	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//app"]}`,
		"lib/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("lib").SetKind(api.TargetVoid)
	})
}`,
		"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//lib")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetStatic).AddFiles("app.c").AddDeps("//lib:lib")
	})
}`,
	})
	libRel := inspectProjectBuildDirs(t, dir, "//lib")["//lib"]
	stagingRel := filepath.ToSlash(filepath.Join(libRel, "staging"))
	writeCLIFiles(t, dir, map[string]string{
		stagingRel + "/include/pub.h": "",
		"app/app.c":                   "#include \"../" + stagingRel + "/include/pub.h\"\n",
	})
	stdout, stderr, code := runInspectCommand(t, dir, "deps", "check", "--json")
	var env depsCheckEnvelope
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("decode deps check: %v\n%s\n%s", err, stdout, stderr)
	}
	if code == 0 || len(env.Issues) != 1 || env.Issues[0].Kind != "header-boundary" ||
		!strings.Contains(env.Issues[0].Message, "private header inclusion") || !strings.Contains(env.Issues[0].Message, "//app:app") {
		t.Fatalf("expected non-explicit default staging header to stay private, exit %d: %+v", code, env)
	}
}
