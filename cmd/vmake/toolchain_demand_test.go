package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spock2300/vmake/internal/storage"
	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func demandFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func registerImageCompiler(t *testing.T, project string) string {
	t.Helper()
	producer := toolchain.GetBuiltinHost()
	producer.Name = "test-producer-" + storage.OwnerKey(project)[:12]
	for _, tool := range producer.Tools.Entries() {
		if *tool.Value != "" {
			path, err := exec.LookPath(*tool.Value)
			if err != nil {
				t.Fatal(err)
			}
			*tool.Value = path
		}
	}
	if err := toolchain.GetManager().RegisterToolchain(producer.Name, producer); err != nil {
		t.Fatal(err)
	}
	return producer.Name
}

func TestAssemblyConsumesUpstreamImage(t *testing.T) {
	project, state := canonicalTempDir(t), t.TempDir()
	if err := os.CopyFS(project, os.DirFS("testdata/toolchain-demand")); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(project, "configs", "default.json")
	writeProjectFile(t, configPath, strings.Replace(string(demandFile(t, configPath)), "arm-none-eabi", registerImageCompiler(t, project), 1))
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	selection := []string{"--unit", "firmware"}
	run := func(args ...string) string {
		t.Helper()
		stdout, stderr, code := runCLI(t, project, state, nil, append(args, selection...)...)
		if code != 0 {
			t.Fatalf("%v: exit %d\n%s\n%s", args, code, stdout, stderr)
		}
		return stdout
	}
	doc := decodeInspectEnvelope(t, run("inspect"))
	var out string
	for _, u := range doc.Data.Units {
		if u.Name != "firmware" {
			continue
		}
		if u.Toolchain != "host" {
			t.Fatalf("assembly inherited producer toolchain %q", u.Toolchain)
		}
		pkg := inspectPackageNamed(t, &inspectData{Packages: u.Packages}, "//firmware")
		bundle := inspectTargetNamed(t, pkg, "bundle")
		if len(bundle.UnitDeps) != 1 || bundle.UnitDeps[0].Raw != "@app://app:app" {
			t.Fatalf("bundle inputs: %+v", bundle.UnitDeps)
		}
		out = filepath.Join(pkg.BuildDir, "bundle.img")
	}
	if !filepath.IsAbs(out) {
		t.Fatalf("inspect did not report an absolute assembly directory: %q", out)
	}
	inspectDir := func(args ...string) string {
		t.Helper()
		doc := decodeInspectEnvelope(t, run(append([]string{"inspect", "--no-targets"}, args...)...))
		for _, u := range doc.Data.Units {
			if u.Name == "firmware" {
				return inspectPackageNamed(t, &inspectData{Packages: u.Packages}, "//firmware").BuildDir
			}
		}
		t.Fatal("firmware unit not inspected")
		return ""
	}
	if dir := inspectDir(); dir != filepath.Dir(out) {
		t.Fatalf("inspect --no-targets buildDir = %s, bundle = %s", dir, out)
	}
	runs := filepath.Join(project, "firmware", "runs")
	if _, err := os.Stat(runs); !os.IsNotExist(err) {
		t.Fatalf("assembly ran during inspect: %v", err)
	}
	check := func(marker string, count int) {
		t.Helper()
		run("build", "--install")
		installed := filepath.Join(project, "install", "bundle.img")
		got := demandFile(t, installed)
		report := loadBuildReport(t, project)
		if a := report.Artifacts; len(a) != 1 || a[0].Unit != "firmware" || a[0].Package != "//firmware" || a[0].BuildPath != out || a[0].InstallPath != installed || a[0].SHA256 != fmt.Sprintf("%x", sha256.Sum256(got)) {
			t.Fatalf("artifacts do not describe installed bundle: %+v", a)
		}
		var image []byte
		for _, target := range report.Targets {
			if target.Unit == "app" && target.Package == "//app" && target.Target == "app" && len(target.Outputs) == 1 {
				image = demandFile(t, target.Outputs[0])
			}
		}
		if !bytes.Contains(image, []byte(marker)) || !bytes.Equal(got, image) || !bytes.Equal(got, demandFile(t, out)) {
			t.Fatalf("installed bundle does not match %s with marker %q", out, marker)
		}
		if paths := string(demandFile(t, runs)); paths != strings.Repeat(out+"\n", count) {
			t.Fatalf("callback paths = %q, want %d executions at %s", paths, count, out)
		}
	}
	check("assembly-input-A", 1)
	check("assembly-input-A", 1)
	ccName := toolchain.GetBuiltinHost().Tools.CC
	for _, marker := range []string{"A", "B"} {
		writeCompilerProbe(t, bin, ccName, marker)
		check("assembly-input-A", 1)
	}
	cc, err := exec.LookPath(ccName)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(cc); err != nil {
		t.Fatal(err)
	}
	check("assembly-input-A", 1)
	source := filepath.Join(project, "app", "main.c")
	writeProjectFile(t, source, strings.Replace(string(demandFile(t, source)), "assembly-input-A", "assembly-input-B", 1))
	check("assembly-input-B", 2)

	mf, err := pipeline.LoadInstallManifest(filepath.Join(project, "install", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(mf.Packages, func(p pipeline.InstallManifestEntry) bool {
		return p.Name == "//firmware" && slices.Equal(p.Units, []string{"firmware"})
	}) {
		t.Fatalf("manifest missing installed firmware: %+v", mf.Packages)
	}
	other := []string{"-s", "@firmware:optimization=s"}
	otherOut := filepath.Join(inspectDir(other...), "bundle.img")
	if otherOut == out {
		t.Fatal("optimization did not affect assembly layout")
	}
	run(append([]string{"build"}, other...)...)
	run("clean")
	if _, err := os.Stat(filepath.Dir(out)); !os.IsNotExist(err) {
		t.Fatalf("clean left assembly directory: %v", err)
	}
	demandFile(t, otherOut)
	stdout, stderr, code := runCLI(t, project, state, nil, "build", "--unit", "firmware", "-s", "@firmware:toolchain=no-such-fw-toolchain")
	if code != 1 || !strings.Contains(stderr, `unit "firmware": toolchain: invalid choice (available:`) || strings.Contains(stdout+stderr, "no-such-fw-toolchain") {
		t.Fatalf("unknown consumer toolchain: exit %d\n%s\n%s", code, stdout, stderr)
	}
	stdout, stderr, code = runCLI(t, project, state, nil, "build", "--unit", "firmware", "-i", "-s", "@app:toolchain=host")
	if code == 0 || !strings.Contains(stdout+stderr, `unit "app"`) || !strings.Contains(stdout+stderr, ccName) {
		t.Fatalf("missing producer compiler: exit %d\n%s\n%s", code, stdout, stderr)
	}
}

func TestIndependentPackageWithCompilerBoundSibling(t *testing.T) {
	project, state := canonicalTempDir(t), t.TempDir()
	producer := registerImageCompiler(t, project)
	writeCLIFiles(t, project, map[string]string{
		"vmake.json": `{"roots":["//","//image"]}`,
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) { ctx.SetCompilerIndependent(true) })
	p.OnBuild(func(ctx *api.BuildContext) { ctx.Target("policy").SetKind(api.TargetVoid) })
}`,
		"image/build.go": fmt.Sprintf(`package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) { ctx.ToolchainOption().SetDefault(%q) })
	p.OnBuild(func(ctx *api.BuildContext) { ctx.Target("image").SetKind(api.TargetBinary).AddFiles("main.c") })
}`, producer),
		"image/main.c": "int main(void) { return 0; }\n",
	})
	t.Setenv("PATH", t.TempDir())
	for _, cmd := range []string{"inspect", "build"} {
		if stdout, stderr, code := runCLI(t, project, state, nil, cmd); code != 0 {
			t.Fatalf("%s required the unused default compiler: %s\n%s", cmd, stdout, stderr)
		}
	}
}

func TestUndeclaredHostBuildKeepsDefaultCompilerCheck(t *testing.T) {
	project := canonicalTempDir(t)
	tc := toolchain.GetBuiltinHost()
	tc.Name = "default-" + storage.OwnerKey(project)[:12]
	tc.Tools.CC = filepath.Join(project, "missing-default-cc")
	if err := toolchain.GetManager().RegisterToolchain(tc.Name, tc); err != nil {
		t.Fatal(err)
	}
	writeCLIFiles(t, project, map[string]string{
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) { ctx.SetHostPackage(true) })
	p.OnBuild(func(ctx *api.BuildContext) { ctx.Target("tool").SetKind(api.TargetBinary).AddFiles("main.c") })
}`,
		"main.c": "int main(void) { return 0; }\n",
	})
	stdout, stderr, code := runCLI(t, project, t.TempDir(), nil, "build", "-s", "toolchain="+tc.Name)
	if code == 0 || !strings.Contains(stdout+stderr, "missing-default-cc") {
		t.Fatalf("legacy default compiler check: exit %d\n%s\n%s", code, stdout, stderr)
	}
}

func TestMixedPackageRequiresCompiler(t *testing.T) {
	project, state := canonicalTempDir(t), t.TempDir()
	writeCLIFiles(t, project, map[string]string{
		"part.c": "int part(void);\nint part(void) { return 1; }\n",
		"build.go": `package main
import (
	"os"

	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("part").SetKind(api.TargetStatic).AddFiles("part.c")
		out := ctx.BuildPath("path.txt")
		ctx.Target("bundle").SetKind(api.TargetVoid).AddDeps("part").AddInputs("part.c").AddOutputs(out).SetInstall(true).
			SetBuildFunc(func(act *api.ActionContext) error { return os.WriteFile(out, []byte(out), 0644) })
	})
}`,
	})
	stdout, stderr, code := runCLI(t, project, state, nil, "inspect")
	if code != 0 {
		t.Fatalf("inspect: %s\n%s", stdout, stderr)
	}
	pkg := inspectPackageNamed(t, decodeInspectEnvelope(t, stdout).Data, "//")
	stdout, stderr, code = runCLI(t, project, state, nil, "build", "--install")
	if code != 0 {
		t.Fatalf("build: %s\n%s", stdout, stderr)
	}
	if captured := string(demandFile(t, filepath.Join(project, "install", "path.txt"))); captured != filepath.Join(pkg.BuildDir, "path.txt") {
		t.Fatalf("callback captured %q, inspect buildDir = %s", captured, pkg.BuildDir)
	}
	t.Setenv("PATH", t.TempDir())
	stdout, stderr, code = runCLI(t, project, state, nil, "build", "--install")
	if code == 0 || !strings.Contains(stdout+stderr, toolchain.GetBuiltinHost().Tools.CC) {
		t.Fatalf("mixed build without compiler: exit %d\n%s\n%s", code, stdout, stderr)
	}
}

func TestCompilerIndependentUsesImageBytes(t *testing.T) {
	project, state := canonicalTempDir(t), t.TempDir()
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) { ctx.SetCompilerIndependent(true) })
	p.OnBuild(func(ctx *api.BuildContext) {
		in, out := ctx.BuildPath("upstream.bin"), ctx.BuildPath("bundle.bin")
		ctx.Target("pack").SetKind(api.TargetVoid).AddInputs(in).AddOutputs(out).SetInstall(true).
			SetBuildFunc(func(act *api.ActionContext) error {
				data, err := os.ReadFile(in); if err != nil { return err }; return os.WriteFile(out, data, 0644)
			})
	})
}`)
	stdout, stderr, code := runCLI(t, project, state, nil, "inspect", "--no-targets")
	if code != 0 {
		t.Fatalf("inspect: %s\n%s", stdout, stderr)
	}
	dir := inspectPackageNamed(t, decodeInspectEnvelope(t, stdout).Data, "//").BuildDir
	in := filepath.Join(dir, "upstream.bin")
	for i, test := range []struct {
		bytes, status string
		stamp         int64
	}{
		{"A", "built", 1000}, {"A", "up-to-date", 1001}, {"B", "built", 1001},
	} {
		if i == 1 {
			bin := t.TempDir()
			writeCompilerProbe(t, bin, toolchain.GetBuiltinHost().Tools.CC, "unused")
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		}
		writeProjectFile(t, in, test.bytes)
		stamp := time.Unix(test.stamp, 0)
		if err := os.Chtimes(in, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		stdout, stderr, code := runCLI(t, project, state, nil, "build", "-i")
		if code != 0 {
			t.Fatalf("build: %s\n%s", stdout, stderr)
		}
		if targets := loadBuildReport(t, project).Targets; len(targets) != 1 || targets[0].Status != test.status || string(demandFile(t, filepath.Join(project, "install", "bundle.bin"))) != test.bytes {
			t.Fatalf("input %s at %v: targets %+v, want %s and matching bytes", test.bytes, stamp, targets, test.status)
		}
	}
}

func TestCompilerIndependentRecipeErrors(t *testing.T) {
	for _, tc := range []struct{ name, body, problem string }{
		{"mixed", `ctx.Target("part").SetKind(api.TargetStatic)`, "part"},
		{"default-binary", `ctx.Target("binary")`, "binary"},
		{"post-link", `t.AddPostLinkHex()`, "objcopy"},
		{"sources", `t.AddFiles("part.c")`, "pack"},
		{"env", `t.SetBuildFunc(func(act *api.ActionContext) error { _ = act.Env(); return nil })`, "Env"},
		{"callback", `t.SetBuildFunc(func(act *api.ActionContext) error { _ = act.CC(); return nil })`, "CC"},
		{"make", `t.SetBuildFunc(func(act *api.ActionContext) error { act.Make(); return nil })`, "Make"},
		{"cmake", `t.SetBuildFunc(func(act *api.ActionContext) error { act.CMakeBuild(); return nil })`, "CMakeBuild"},
		{"missing-signer", `t.SetBuildFunc(func(act *api.ActionContext) error { act.Run("no-such-firmware-signer"); return nil })`, "no-such-firmware-signer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project, state := canonicalTempDir(t), t.TempDir()
			writeProjectFile(t, filepath.Join(project, "build.go"), fmt.Sprintf(`package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) { ctx.SetCompilerIndependent(true) })
	p.OnBuild(func(ctx *api.BuildContext) {
		t := ctx.Target("pack").SetKind(api.TargetVoid)
		_ = t
		%s
	})
}`, tc.body))
			t.Setenv("PATH", t.TempDir())
			if tc.name == "env" {
				if stdout, stderr, code := runCLI(t, project, state, nil, "inspect", "--no-targets"); code != 0 {
					t.Fatalf("--no-targets executed OnBuild: %s\n%s", stdout, stderr)
				}
			}
			stdout, stderr, code := runCLI(t, project, state, nil, "build")
			if code == 0 || !strings.Contains(stderr, tc.problem) || !strings.Contains(stderr, "//") || (tc.name != "missing-signer" && !strings.Contains(stderr, "compiler-independent")) {
				t.Fatalf("%s: exit %d\n%s\n%s", tc.name, code, stdout, stderr)
			}
		})
	}
}

func TestCompilerIndependentChecksDefinition(t *testing.T) {
	project := canonicalTempDir(t)
	tc := toolchain.GetBuiltinHost()
	tc.Name = "invalid-packer-" + storage.OwnerKey(project)[:12]
	tc.Tools.CC = ""
	if err := toolchain.GetManager().RegisterToolchain(tc.Name, tc); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) { ctx.SetCompilerIndependent(true) })
}`)
	for _, cmd := range []string{"inspect", "build"} {
		stdout, stderr, code := runCLI(t, project, t.TempDir(), nil, cmd, "-s", "toolchain="+tc.Name)
		if code == 0 || !strings.Contains(stdout+stderr, tc.Name) || !strings.Contains(strings.ToLower(stdout+stderr), "cc is not configured") {
			t.Fatalf("%s accepted an invalid definition or reported the wrong cause: %s\n%s", cmd, stdout, stderr)
		}
	}
}

func TestCompilerIndependentToolchainImport(t *testing.T) {
	project := canonicalTempDir(t)
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)
func Main(p *api.Package) {
	_ = toolchain.GetManager
}`)
	stdout, stderr, code := runCLI(t, project, t.TempDir(), nil, "build")
	if code == 0 || !strings.Contains(stderr, "pkg/toolchain") || !strings.Contains(stderr, "removed from build scripts") {
		t.Fatalf("expected pkg/toolchain import rejection: exit %d\n%s\n%s", code, stdout, stderr)
	}

	script := `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) { ctx.SetCompilerIndependent(%t) })
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("pack").SetKind(api.TargetVoid).SetBuildFunc(func(act *api.ActionContext) error {
			_ = act.ToolPrefix()
			return nil
		})
	})
}`
	for _, independent := range []bool{false, true} {
		writeProjectFile(t, filepath.Join(project, "build.go"), fmt.Sprintf(script, independent))
		stdout, stderr, code := runCLI(t, project, t.TempDir(), nil, "build")
		if (code != 0) != independent || (independent && !strings.Contains(stderr, "compiler-independent")) {
			t.Fatalf("direct tool access (independent=%v): exit %d\n%s\n%s", independent, code, stdout, stderr)
		}
	}
}

func TestCompilerIndependentConfigureDepsToolchain(t *testing.T) {
	project := canonicalTempDir(t)
	t.Setenv("PATH", t.TempDir())
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) { ctx.SetCompilerIndependent(true) })
	p.OnConfigureDeps(func(ctx *api.DepConfigContext) {
		_ = ctx.TargetOS()
		_ = ctx.TargetTriple()
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		if ctx.ToolchainName() != "" {
			panic("compiler-independent BuildContext must report empty ToolchainName")
		}
		ctx.Target("pack").SetKind(api.TargetVoid)
	})
}`)
	stdout, stderr, code := runCLI(t, project, t.TempDir(), nil, "build")
	if code != 0 {
		t.Fatalf("compiler-independent OnConfigureDeps without compiler failed: exit %d\n%s\n%s", code, stdout, stderr)
	}

	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) { ctx.SetCompilerIndependent(true) })
	p.OnConfigureDeps(func(ctx *api.DepConfigContext) {
		_ = ctx.ToolchainName()
	})
}`)
	stdout, stderr, code = runCLI(t, project, t.TempDir(), nil, "build")
	if code == 0 || !strings.Contains(stderr, "ToolchainName") {
		t.Fatalf("expected DepConfigContext.ToolchainName rejection: exit %d\n%s\n%s", code, stdout, stderr)
	}
}

func TestCompilerIndependentRejectsCapturedConfig(t *testing.T) {
	project := canonicalTempDir(t)
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	var captured *api.ConfigContext
	p.OnConfig(func(ctx *api.ConfigContext) { captured = ctx })
	p.OnBuild(func(ctx *api.BuildContext) { captured.SetCompilerIndependent(true) })
}`)
	stdout, stderr, code := runCLI(t, project, t.TempDir(), nil, "build")
	if code == 0 || !strings.Contains(stderr, "SetCompilerIndependent") || !strings.Contains(stderr, "OnConfig") {
		t.Fatalf("late declaration on captured context: exit %d\n%s\n%s", code, stdout, stderr)
	}
}

func TestCompilerIndependentRequiresStaticDeclaration(t *testing.T) {
	project := canonicalTempDir(t)
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("pure").SetDefault(true)
		ctx.When(api.Enabled("pure"), func(ctx *api.ConfigContext) {
			ctx.SetCompilerIndependent(true)
		})
	})
}`)
	stdout, stderr, code := runCLI(t, project, t.TempDir(), nil, "inspect", "--no-targets")
	if code == 0 || !strings.Contains(stderr, "SetCompilerIndependent") || !strings.Contains(stderr, "OnConfig") {
		t.Fatalf("declaration in When: exit %d\n%s\n%s", code, stdout, stderr)
	}
}

func writeCompilerProbe(t *testing.T, dir, name, marker string) string {
	t.Helper()
	script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo probe; else echo " + marker + "; fi\n"
	if runtime.GOOS == "windows" {
		name += ".cmd"
		script = "@echo off\r\nif \"%1\"==\"--version\" (echo probe) else (echo " + marker + ")\r\n"
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(1700000000, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestIncrementalVoidRequiresCurrentCompiler(t *testing.T) {
	host := toolchain.GetBuiltinHost()
	for _, tc := range []struct{ name, command string }{
		{"callback-env", `act.Env()["CC"]`},
		{"callback-cc", `act.CC()`},
		{"opaque", fmt.Sprintf("%q", host.Tools.CC)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project, state, bin := canonicalTempDir(t), t.TempDir(), t.TempDir()
			for _, tool := range host.Tools.Entries() {
				if *tool.Value != "" {
					writeCompilerProbe(t, bin, *tool.Value, "A")
				}
			}
			t.Setenv("PATH", bin)
			writeProjectFile(t, filepath.Join(project, "build.go"), fmt.Sprintf(`package main
import (
	"os"
	"os/exec"

	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		out := ctx.BuildPath("identity.txt")
		ctx.Target("probe").SetKind(api.TargetVoid).AddInputs("build.go").AddOutputs(out).SetInstall(true).
			SetBuildFunc(func(act *api.ActionContext) error {
				data, err := exec.Command(%s, "--emit").Output()
				if err != nil { return err }
				return os.WriteFile(out, data, 0644)
			})
	})
}
`, tc.command))
			check := func(want, status string) {
				t.Helper()
				stdout, stderr, code := runCLI(t, project, state, nil, "build", "--install")
				if code != 0 {
					t.Fatalf("build: exit %d\n%s\n%s", code, stdout, stderr)
				}
				if got := strings.TrimSpace(string(demandFile(t, filepath.Join(project, "install", "identity.txt")))); got != want {
					t.Fatalf("installed compiler output %q, want %q", got, want)
				}
				if targets := loadBuildReport(t, project).Targets; len(targets) != 1 || targets[0].Status != status {
					t.Fatalf("targets = %+v, want %s", targets, status)
				}
			}
			check("A", "built")
			check("A", "up-to-date")
			cc := writeCompilerProbe(t, bin, host.Tools.CC, "B")
			check("B", "built")
			if err := os.Remove(cc); err != nil {
				t.Fatal(err)
			}
			stdout, stderr, code := runCLI(t, project, state, nil, "build", "--install")
			if code == 0 || !strings.Contains(stdout+stderr, host.Tools.CC) {
				t.Fatalf("build without compiler: exit %d\n%s\n%s", code, stdout, stderr)
			}
		})
	}
}
