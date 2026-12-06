package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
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
	cfg := &config.ConfigFile{Version: config.ConfigVersion}
	got := testApp(t).resolveDoctorPreferredToolchain(dir, cfg)
	if got != "arm-none-eabi" {
		t.Fatalf("preferred toolchain = %q, want arm-none-eabi", got)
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
