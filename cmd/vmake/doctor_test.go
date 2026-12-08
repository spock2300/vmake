package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/buildscript"
)

func TestCheckAutoWireNoRequires(t *testing.T) {
	dir := t.TempDir()
	src := makeBuildGoInDir(dir, "clean", `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("*.c")
	})
}`)
	findings := checkAutoWire(src)
	if len(findings) != 0 {
		t.Errorf("no AddRequires → no findings, got %v", findings)
	}
}

func TestCheckAutoWireWithAddDeps(t *testing.T) {
	dir := t.TempDir()
	src := makeBuildGoInDir(dir, "explicit", `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) { ctx.AddRequires("lib") })
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddDeps("lib:lib")
	})
}`)
	findings := checkAutoWire(src)
	if len(findings) != 0 {
		t.Errorf("explicit AddDeps → no findings, got %v", findings)
	}
}

func TestCheckAutoWireWithUseRequires(t *testing.T) {
	dir := t.TempDir()
	src := makeBuildGoInDir(dir, "use-requires", `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) { ctx.AddRequires("lib") })
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).UseRequires()
	})
}`)
	findings := checkAutoWire(src)
	if len(findings) != 0 {
		t.Errorf("UseRequires → no findings, got %v", findings)
	}
}

func TestCheckAutoWireMissingAddDeps(t *testing.T) {
	dir := t.TempDir()
	src := makeBuildGoInDir(dir, "implicit", `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) { ctx.AddRequires("lib") })
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("*.c")
	})
}`)
	findings := checkAutoWire(src)
	if len(findings) != 1 {
		t.Fatalf("implicit dep → 1 finding, got %d", len(findings))
	}
	if findings[0].Category != "autoWire" {
		t.Errorf("category = %q", findings[0].Category)
	}
	if findings[0].Severity != "warn" {
		t.Errorf("severity = %q", findings[0].Severity)
	}
}

func TestCheckAutoWireOnRequireWithoutAddRequires(t *testing.T) {
	dir := t.TempDir()
	src := makeBuildGoInDir(dir, "empty-require", `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) {})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary)
	})
}`)
	findings := checkAutoWire(src)
	// OnRequire present but no AddRequires — should not warn (no deps to wire)
	if len(findings) != 0 {
		t.Errorf("OnRequire without AddRequires → no findings, got %v", findings)
	}
}

func TestHasSetRootTrue(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "build.go")
	_ = os.WriteFile(path, []byte(`package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) { p.SetRoot(true) }`), 0644)
	if !hasSetRoot(buildscript.Source{Path: path, Dir: dir}) {
		t.Error("hasSetRoot should detect SetRoot(true)")
	}
}

func TestHasSetRootFalse(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "build.go")
	_ = os.WriteFile(path, []byte(`package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) { p.OnBuild(func(ctx *api.BuildContext) {}) }`), 0644)
	if hasSetRoot(buildscript.Source{Path: path, Dir: dir}) {
		t.Error("hasSetRoot should return false when no SetRoot(true)")
	}
}

func TestHasSetRootInSiblingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "build.go")
	_ = os.WriteFile(path, []byte("package main\nfunc Main() {}\n"), 0644)
	if err := os.WriteFile(filepath.Join(dir, "root.go"), []byte("package main\nfunc root() { _ = \"SetRoot(true)\" }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if !hasSetRoot(buildscript.Source{Path: path, Dir: dir}) {
		t.Error("hasSetRoot should scan sibling files")
	}
}

func TestHasSetRootMissingFile(t *testing.T) {
	if hasSetRoot(buildscript.Source{Path: "/nonexistent/build.go"}) {
		t.Error("hasSetRoot should return false for missing file")
	}
}

func TestCheckAutoWireMissingFile(t *testing.T) {
	src := buildscript.Source{Path: "/nonexistent/build.go"}
	findings := checkAutoWire(src)
	if len(findings) != 0 {
		t.Errorf("missing file → no findings, got %v", findings)
	}
}

func TestCheckAutoWireAddDepsInSiblingFile(t *testing.T) {
	dir := t.TempDir()
	src := makeBuildGoInDir(dir, "split", `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) { ctx.AddRequires("lib") })
}`)
	if err := os.WriteFile(filepath.Join(dir, "targets.go"), []byte("package main\nfunc targets() string { return \"AddDeps\" }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	findings := checkAutoWire(src)
	if len(findings) != 0 {
		t.Errorf("AddDeps in sibling file → no findings, got %v", findings)
	}
}

func makeBuildGoInDir(dir, pkgName, content string) buildscript.Source {
	path := filepath.Join(dir, "build.go")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		panic(err)
	}
	return buildscript.Source{
		Name: pkgName,
		Path: path,
		Dir:  dir,
	}
}

func TestResolveDoctorPreferredToolchainReadOnly(t *testing.T) {
	dir := t.TempDir()
	chipDir := filepath.Join(dir, "chip")
	if err := os.MkdirAll(chipDir, 0755); err != nil {
		t.Fatal(err)
	}
	makeBuildGoInDir(dir, "//", `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) { ctx.AddRequires("//chip") })
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.GlobalOption("chip").SetType(api.OptionChoice).SetValues("demo-chip").SetDefault("demo-chip")
	})
}`)
	makeBuildGoInDir(chipDir, "chip", `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetChipProfile(api.ChipProfile{
			Name:               "demo-chip",
			PreferredToolchain: "arm-none-eabi",
			TargetOS:           "none",
			TargetTriple:       "arm-none-eabi",
		})
	})
}`)
	targets, ok := testApp(t).resolveDoctorTargetsReadOnly(dir)
	if !ok || len(targets) != 1 || targets[0].Name != "arm-none-eabi" {
		t.Fatalf("doctor targets = %+v (ok=%v), want [arm-none-eabi]", targets, ok)
	}
	if _, err := os.Stat(filepath.Join(dir, ".vmake")); !os.IsNotExist(err) {
		t.Fatalf("doctor fallback created .vmake: %v", err)
	}
}

func TestDoctorScriptExportsAndPureHelperContainer(t *testing.T) {
	t.Run("pure script helper container without build.go passes doctor", func(t *testing.T) {
		dir := canonicalTempDir(t)
		state := canonicalTempDir(t)
		writeCLIFiles(t, dir, map[string]string{
			"vmake.json": `{
				"script": {
					"module": "acme-helpers",
					"root": ".",
					"exports": ["buildlib/common"]
				}
			}`,
			"buildlib/common/common.go": `package common
func Tag() string { return "ok" }
`,
		})
		stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "doctor")
		if code != 0 {
			t.Fatalf("doctor failed on pure helper container (code=%d): stdout=%s stderr=%s", code, stdout, stderr)
		}
		if strings.Contains(stdout+stderr, "no build.go files found") {
			t.Fatalf("unexpected no build.go error:\nstdout=%s\nstderr=%s", stdout, stderr)
		}
	})

	t.Run("doctor rejects missing script.exports dir or dir with only test go files", func(t *testing.T) {
		dir := canonicalTempDir(t)
		state := canonicalTempDir(t)
		writeCLIFiles(t, dir, map[string]string{
			"vmake.json": `{
				"script": {
					"module": "acme-helpers",
					"root": ".",
					"exports": ["buildlib/missing", "buildlib/testonly"]
				}
			}`,
			"buildlib/testonly/only_test.go": `package testonly
import "testing"
func TestDummy(t *testing.T) {}
`,
		})
		stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "doctor")
		if code == 0 {
			t.Fatalf("expected doctor to fail for invalid script.exports, got code=0\nstdout=%s\nstderr=%s", stdout, stderr)
		}
		combined := stdout + stderr
		if !strings.Contains(combined, "buildlib/missing") {
			t.Fatalf("expected error mentioning buildlib/missing, got:\n%s", combined)
		}
		if !strings.Contains(combined, "buildlib/testonly") {
			t.Fatalf("expected error mentioning buildlib/testonly, got:\n%s", combined)
		}
	})

	t.Run("doctor rejects invalid script.exports and script.imports syntax", func(t *testing.T) {
		dir := canonicalTempDir(t)
		state := canonicalTempDir(t)
		writeCLIFiles(t, dir, map[string]string{
			"vmake.json": `{
				"script": {
					"module": "acme-helpers",
					"exports": ["internal/secret"]
				}
			}`,
		})
		stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "doctor")
		if code == 0 {
			t.Fatalf("expected doctor to fail for invalid script.exports syntax, got code=0\nstdout=%s", stdout)
		}
		if !strings.Contains(stdout+stderr, "internal/secret") {
			t.Fatalf("expected manifest error mentioning internal/secret, got:\nstdout=%s\nstderr=%s", stdout, stderr)
		}
	})
}

func TestDoctorFilteredChipMultiUnitAndConflict(t *testing.T) {
	chipF539 := `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetChipProfile(api.ChipProfile{
			Name:               "py32f539",
			PreferredToolchain: "missing-f539-tc",
			TargetOS:           "none",
			TargetTriple:       "arm-none-eabi",
		})
	})
}`
	chipF537 := `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetChipProfile(api.ChipProfile{
			Name:               "py32f537",
			PreferredToolchain: "missing-f537-tc",
			TargetOS:           "none",
			TargetTriple:       "arm-none-eabi",
		})
	})
}`
	appScript := `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("board").SetType(api.OptionChoice).SetValues("f539", "both").SetDefault("f539")
	})
	p.OnRequire(func(ctx *api.RequireContext) {
		if ctx.When("board", "f539") {
			ctx.AddRequires("//chip/py32f539")
		}
		if ctx.When("board", "both") {
			ctx.AddRequires("//chip/py32f539", "//chip/py32f537")
		}
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid).UseRequires()
	})
}`
	bootScript := `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//chip/py32f539")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("boot").SetKind(api.TargetVoid).UseRequires()
	})
}`
	fwScript := `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("firmware").SetKind(api.TargetVoid)
	})
}`

	t.Run("single-unit board selection in multi-chip workspace diagnoses active chip toolchain", func(t *testing.T) {
		dir := canonicalTempDir(t)
		state := canonicalTempDir(t)
		writeCLIFiles(t, dir, map[string]string{
			"vmake.json":              `{"roots": ["//app"]}`,
			"app/build.go":            appScript,
			"chip/py32f539/build.go":  chipF539,
			"chip/py32f537/build.go":  chipF537,
		})
		stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "doctor")
		combined := stdout + stderr
		if code == 0 {
			t.Fatalf("expected error for missing chip toolchain, got code=0:\n%s", combined)
		}
		if !strings.Contains(combined, "missing-f539-tc") {
			t.Fatalf("expected doctor to diagnose missing-f539-tc, got:\n%s", combined)
		}
		if strings.Contains(combined, `selected toolchain "host"`) {
			t.Fatalf("doctor must not fall back to host:\n%s", combined)
		}
	})

	t.Run("multi-unit diagnoses each unique unit toolchain with unit attribution and --toolchain overrides", func(t *testing.T) {
		dir := canonicalTempDir(t)
		state := canonicalTempDir(t)
		writeCLIFiles(t, dir, map[string]string{
			"vmake.json":             `{"roots": ["//firmware"]}`,
			"app/build.go":           appScript,
			"boot/build.go":          bootScript,
			"firmware/build.go":      fwScript,
			"chip/py32f539/build.go": chipF539,
			"chip/py32f537/build.go": chipF537,
			"configs/default.json": `{
  "version": "1",
  "units": {
    "app": { "root": "//app" },
    "boot": { "root": "//boot" },
    "firmware": { "root": "//firmware" }
  }
}`,
		})
		stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "doctor")
		combined := stdout + stderr
		if code == 0 {
			t.Fatalf("expected error for missing-f539-tc on app/boot units, got code=0:\n%s", combined)
		}
		if !strings.Contains(combined, "missing-f539-tc") || !strings.Contains(combined, "app, boot") {
			t.Fatalf("expected missing-f539-tc attributed to app, boot:\n%s", combined)
		}
		if !strings.Contains(combined, `selected toolchain "host" (units: firmware)`) {
			t.Fatalf("expected host toolchain attributed to firmware unit:\n%s", combined)
		}

		ovOut, ovErr, _ := runCLI(t, dir, state, []string{"HOME=" + state}, "doctor", "--toolchain", "host")
		ovCombined := ovOut + ovErr
		if strings.Contains(ovCombined, "missing-f539-tc") {
			t.Fatalf("--toolchain host should override multi-unit chip resolution:\n%s", ovCombined)
		}
		if !strings.Contains(ovCombined, `selected toolchain "host"`) {
			t.Fatalf("--toolchain host should diagnose host:\n%s", ovCombined)
		}
	})

	t.Run("active chip conflict reports error without falling back to host", func(t *testing.T) {
		dir := canonicalTempDir(t)
		state := canonicalTempDir(t)
		writeCLIFiles(t, dir, map[string]string{
			"vmake.json":             `{"roots": ["//app"]}`,
			"app/build.go":           appScript,
			"chip/py32f539/build.go": chipF539,
			"chip/py32f537/build.go": chipF537,
			"configs/default.json": `{
  "version": "1",
  "entries": {
    "//app": { "options": { "board": "both" } }
  }
}`,
		})
		stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "doctor")
		combined := stdout + stderr
		if code == 0 {
			t.Fatalf("expected doctor error on chip conflict, got code=0:\n%s", combined)
		}
		if !strings.Contains(combined, "active chip profile conflict") {
			t.Fatalf("expected chip conflict error, got:\n%s", combined)
		}
		if strings.Contains(combined, `selected toolchain "host"`) {
			t.Fatalf("chip conflict must not fall back to checking host:\n%s", combined)
		}
	})

	t.Run("multi-unit offline fallback preserves per-unit explicit toolchains", func(t *testing.T) {
		dir := canonicalTempDir(t)
		state := canonicalTempDir(t)
		writeCLIFiles(t, dir, map[string]string{
			"vmake.json": `{"roots": ["//firmware"], "modules": {"missing/mod": "1.0.0"}}`,
			"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) { p.AddRequires("missing/mod") }`,
			"firmware/build.go": fwScript,
			"configs/default.json": `{
  "version": "1",
  "units": {
    "app": { "root": "//app", "global": { "toolchain": "missing-offline-tc" } },
    "firmware": { "root": "//firmware" }
  }
}`,
		})
		stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "doctor")
		combined := stdout + stderr
		if code == 0 {
			t.Fatalf("expected doctor error for missing-offline-tc, got code=0:\n%s", combined)
		}
		if !strings.Contains(combined, "missing-offline-tc") || !strings.Contains(combined, "(units: app)") {
			t.Fatalf("expected missing-offline-tc attributed to app unit:\n%s", combined)
		}
		if !strings.Contains(combined, `selected toolchain "host" (units: firmware)`) {
			t.Fatalf("expected host attributed to firmware unit:\n%s", combined)
		}
	})
}
