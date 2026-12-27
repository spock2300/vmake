package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMultiUnitBuildCrossUnitDAGSessionDedupAndUnitFilter(t *testing.T) {
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)

	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//boot","//app"]}`,
		"hosttool/build.go": `package main
import (
	"os"
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetHostPackage(true)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		marker := ctx.BuildPath("tool.txt")
		countFile := filepath.Join(ctx.RecipeDir(), "..", "hosttool_runs.txt")
		ctx.Target("gen").
			SetKind(api.TargetVoid).
			AddInputs("build.go").
			AddOutputs(marker).
			SetBuildFunc(func(act *api.ActionContext) error {
				if err := os.MkdirAll(filepath.Dir(marker), 0755); err != nil {
					return err
				}
				prev, _ := os.ReadFile(countFile)
				_ = os.WriteFile(countFile, append(prev, 'x'), 0644)
				return os.WriteFile(marker, []byte("TOOL_OK"), 0644)
			})
	})
}
`,
		"sdk/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//hosttool")
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("rtos").SetType(api.OptionBool).SetDefault(false)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Warn("declaration-once")
		t := ctx.Target("sdk").
			SetKind(api.TargetStatic).
			AddFiles("sdk.c").
			AddPublicIncludes("include")
		t.UseTargetOutput("//hosttool:gen")
		if ctx.Bool("rtos") {
			t.AddDefines("SDK_RTOS=1")
		} else {
			t.AddDefines("SDK_RTOS=0")
		}
	})
}
`,
		"sdk/include/sdk.h": `int sdk_mode(void);`,
		"sdk/sdk.c": `#include "sdk.h"
int sdk_mode(void) { return SDK_RTOS; }`,
		"boot/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//sdk")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("boot").
			SetKind(api.TargetBinary).
			AddFiles("main.c").
			AddDeps("//sdk:sdk")
	})
}
`,
		"boot/main.c": `#include <stdio.h>
#include "sdk.h"
int main(void) { printf("boot=%d\n", sdk_mode()); return 0; }
`,
		"app/build.go": `package main
import (
	"fmt"
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.AddRequires("//sdk")
	p.OnBuild(func(ctx *api.BuildContext) {
		appT := ctx.Target("app").
			SetKind(api.TargetBinary).
			AddFiles("main.c").
			AddDeps("//sdk:sdk")
		_ = appT.UseTargetOutput("@boot://boot:boot")

		bundleOut := ctx.BuildPath("bundle.txt")
		bundle := ctx.Target("bundle").
			SetKind(api.TargetVoid).
			AddOutputs(bundleOut).
			SetInstall(true).
			AddDeps("app")
		bootBin := bundle.UseTargetOutput("@boot://boot:boot")
		bundle.SetBuildFunc(func(act *api.ActionContext) error {
			info, err := os.Stat(bootBin)
			if err != nil {
				return err
			}
			return os.WriteFile(bundleOut, []byte(fmt.Sprintf("boot_size=%d\n", info.Size())), 0644)
		})
	})
}
`,
		"app/main.c": `#include <stdio.h>
#include "sdk.h"
int main(void) { printf("app=%d\n", sdk_mode()); return 0; }
`,
		"configs/default.json": `{
  "version": "1",
  "units": {
    "boot": {
      "roots": ["//boot"],
      "install": false,
      "global": {
        "options": {
          "debug_info": "on",
          "optimization": "s"
        }
      },
      "entries": {
        "//sdk": {
          "options": {
            "rtos": false
          }
        }
      }
    },
    "app": {
      "roots": ["//app"],
      "global": {
        "options": {
          "debug_info": "on",
          "optimization": "2"
        }
      },
      "entries": {
        "//sdk": {
          "options": {
            "rtos": true
          }
        }
      }
    }
  }
}
`,
	})

	// 1. Full multi-unit build
	stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "build")
	if code != 0 {
		t.Fatalf("multi-unit build failed (code=%d):\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}

	// Host tool must have executed only ONCE across both units via session dedup
	runsBytes, err := os.ReadFile(filepath.Join(dir, "hosttool_runs.txt"))
	if err != nil {
		t.Fatalf("read hosttool_runs.txt: %v", err)
	}
	if len(runsBytes) != 1 {
		t.Fatalf("hosttool executed %d times across 2 units, want 1 (session dedup)", len(runsBytes))
	}

	// compile_commands.json must retain entries from BOTH boot and app units (including two distinct sdk.c builds)
	ccBytes, err := os.ReadFile(filepath.Join(dir, "build", "compile_commands.json"))
	if err != nil {
		t.Fatalf("read compile_commands.json: %v", err)
	}
	var ccEntries []map[string]any
	if err := json.Unmarshal(ccBytes, &ccEntries); err != nil {
		t.Fatalf("parse compile_commands.json: %v", err)
	}
	sdkCount := 0
	hasBootMain, hasAppMain := false, false
	for _, e := range ccEntries {
		f, _ := e["file"].(string)
		f = filepath.ToSlash(f)
		switch {
		case strings.HasSuffix(f, "sdk/sdk.c"):
			sdkCount++
		case strings.HasSuffix(f, "boot/main.c"):
			hasBootMain = true
		case strings.HasSuffix(f, "app/main.c"):
			hasAppMain = true
		}
	}
	if sdkCount != 2 || !hasBootMain || !hasAppMain {
		t.Fatalf("compile_commands.json missing multi-unit TUs: sdkCount=%d boot=%v app=%v total=%d", sdkCount, hasBootMain, hasAppMain, len(ccEntries))
	}

	// 2. --unit boot builds only boot (not app)
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "build", "--unit", "boot")
	if code != 0 {
		t.Fatalf("build --unit boot failed (code=%d): %s\n%s", code, stdout, stderr)
	}
	if got := strings.Count(stderr, "declaration-once"); got != 1 {
		t.Fatalf("OnBuild warning emitted %d times under --unit (want once):\n%s", got, stderr)
	}
	if strings.Contains(stdout, "Building unit app") {
		t.Fatalf("build --unit boot unexpectedly built app:\n%s", stdout)
	}

	// 3. --unit app automatically pulls upstream boot in topological order
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "build", "--unit", "app")
	if code != 0 {
		t.Fatalf("build --unit app failed (code=%d): %s\n%s", code, stdout, stderr)
	}
	bootIdx := strings.Index(stdout, "Building unit boot")
	appIdx := strings.Index(stdout, "Building unit app")
	if bootIdx < 0 || appIdx < 0 || bootIdx > appIdx {
		t.Fatalf("expected boot before app in --unit app output:\n%s", stdout)
	}

	// 4. Ephemeral --set @app:optimization=0 and broadcast --set assertions=off work
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "build", "--set", "@app:optimization=0", "--set", "assertions=off")
	if code != 0 {
		t.Fatalf("build with @unit and broadcast --set failed (code=%d): %s\n%s", code, stdout, stderr)
	}

	// 5. Boot has no upstream unit. Filtering to boot must exclude app.
	checkAudit := func(units []string, flags ...string) {
		t.Helper()
		args := append([]string{"check-symbols", "--strict"}, flags...)
		out, errOut, code := runCLI(t, dir, state, []string{"HOME=" + state}, args...)
		if code != 0 {
			t.Fatalf("%v failed (code=%d): %s\n%s", args, code, out, errOut)
		}

		// PE, Mach-O and ELF without dynamic symbols report one informational
		// finding per binary. Check the selected targets on that path too.
		count := len(units)
		summary, details, _ := strings.Cut(strings.TrimSpace(out), "\n")
		if summary == fmt.Sprintf("Symbol audit: OK (%d artifacts scanned, no discrepancies)", count) && details == "" {
			return
		}
		if summary != fmt.Sprintf("Symbol audit: %d finding(s) across %d artifacts", count, count) ||
			!strings.Contains(details, fmt.Sprintf("[not-applicable] (info, %d)", count)) {
			t.Fatalf("%v: expected %d artifacts, got:\n%s", args, count, out)
		}
		for _, unit := range units {
			subject := fmt.Sprintf("@%s://%s:%s: ", unit, unit, unit)
			if strings.Count(details, subject) != 1 {
				t.Fatalf("%v: expected exactly one result for %s, got:\n%s", args, unit, out)
			}
		}
	}
	checkAudit([]string{"boot"}, "--unit", "boot")
	checkAudit([]string{"boot", "app"})
}

func TestMultiUnitSafetyRejections(t *testing.T) {
	t.Run("rejects cross-unit cycle", func(t *testing.T) {
		dir := canonicalTempDir(t)
		state := canonicalTempDir(t)
		writeCLIFiles(t, dir, map[string]string{
			"vmake.json": `{"roots":["//a","//b"]}`,
			"a/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		t := ctx.Target("a").SetKind(api.TargetVoid).AddOutputs(ctx.BuildPath("a.out"))
		_ = t.UseTargetOutput("@b://b:b")
	})
}
`,
			"b/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		t := ctx.Target("b").SetKind(api.TargetVoid).AddOutputs(ctx.BuildPath("b.out"))
		_ = t.UseTargetOutput("@a://a:a")
	})
}
`,
			"configs/default.json": `{"version":"1","units":{"a":{"roots":["//a"]},"b":{"roots":["//b"]}}}`,
		})
		_, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "build")
		if code == 0 || !strings.Contains(stderr, "circular build unit dependency") {
			t.Fatalf("expected circular unit dependency error, code=%d stderr=%s", code, stderr)
		}
	})

	t.Run("rejects self-unit reference and AddDeps @unit", func(t *testing.T) {
		dir := canonicalTempDir(t)
		state := canonicalTempDir(t)
		writeCLIFiles(t, dir, map[string]string{
			"vmake.json": `{"roots":["//a","//b"]}`,
			"a/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("a").SetKind(api.TargetVoid).AddDeps("@b://b:b")
	})
}
`,
			"b/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("b").SetKind(api.TargetVoid)
	})
}
`,
			"configs/default.json": `{"version":"1","units":{"a":{"roots":["//a"]},"b":{"roots":["//b"]}}}`,
		})
		_, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "build")
		if code == 0 || !strings.Contains(stderr, "not allowed in AddDeps") {
			t.Fatalf("expected AddDeps @unit rejection, code=%d stderr=%s", code, stderr)
		}
	})

	t.Run("rejects cross-unit internal package reference", func(t *testing.T) {
		dir := canonicalTempDir(t)
		state := canonicalTempDir(t)
		writeCLIFiles(t, dir, map[string]string{
			"vmake.json": `{"roots":["//a","//b"]}`,
			"a/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//a/internal/priv")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("a").SetKind(api.TargetVoid)
	})
}
`,
			"a/internal/priv/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("t").SetKind(api.TargetVoid)
	})
}
`,
			"b/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("b").SetKind(api.TargetVoid).UseTargetOutput("@a://a/internal/priv:t")
	})
}
`,
			"configs/default.json": `{"version":"1","units":{"a":{"roots":["//a"]},"b":{"roots":["//b"]}}}`,
		})
		_, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "build")
		if code == 0 || !strings.Contains(stderr, "internal") {
			t.Fatalf("expected cross-unit internal visibility rejection, code=%d stderr=%s", code, stderr)
		}
	})

	t.Run("rejects host package depending on non-host target", func(t *testing.T) {
		dir := canonicalTempDir(t)
		state := canonicalTempDir(t)
		writeCLIFiles(t, dir, map[string]string{
			"vmake.json": `{"roots":["//app","//tools"]}`,
			"tools/tool/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("gen").SetKind(api.TargetVoid)
	})
}
`,
			"app/host/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//tools/tool")
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetHostPackage(true)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("host").SetKind(api.TargetVoid).UseTargetOutput("@tools://tools/tool:gen")
	})
}
`,
			"configs/default.json": `{"version":"1","units":{"app":{"roots":["//app/host"]},"tools":{"roots":["//tools/tool"]}}}`,
		})
		_, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "build")
		if code == 0 || !strings.Contains(stderr, "cannot depend on non-host target") {
			t.Fatalf("expected host directionality rejection, code=%d stderr=%s", code, stderr)
		}
	})

	t.Run("rejects cross-unit test target reference", func(t *testing.T) {
		dir := canonicalTempDir(t)
		state := canonicalTempDir(t)
		writeCLIFiles(t, dir, map[string]string{
			"vmake.json": `{"roots":["//a","//b"]}`,
			"a/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("t").SetKind(api.TargetVoid).SetTest(true)
	})
}
`,
			"b/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("b").SetKind(api.TargetVoid).UseTargetOutput("@a://a:t")
	})
}
`,
			"configs/default.json": `{"version":"1","units":{"a":{"roots":["//a"]},"b":{"roots":["//b"]}}}`,
		})
		_, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "build")
		if code == 0 || !strings.Contains(stderr, "cannot reference test target") {
			t.Fatalf("expected test-target rejection, code=%d stderr=%s", code, stderr)
		}
	})

	t.Run("rejects --unit on single-unit config", func(t *testing.T) {
		dir := canonicalTempDir(t)
		state := canonicalTempDir(t)
		writeCLIFiles(t, dir, map[string]string{
			"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid)
	})
}
`,
		})
		_, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "build", "--unit", "default")
		if code == 0 || !strings.Contains(stderr, "only valid for multi-unit") {
			t.Fatalf("expected --unit single-unit rejection, code=%d stderr=%s", code, stderr)
		}
		_, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "check-symbols", "--unit", "default")
		if code == 0 || !strings.Contains(stderr, "only valid for multi-unit") {
			t.Fatalf("expected check-symbols --unit single-unit rejection, code=%d stderr=%s", code, stderr)
		}
	})
}
