package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/spock2300/vmake/internal/storage"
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

func TestAssemblyConsumesUpstreamImage(t *testing.T) {
	project, state := canonicalTempDir(t), t.TempDir()
	if err := os.CopyFS(project, os.DirFS("testdata/toolchain-demand")); err != nil {
		t.Fatal(err)
	}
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
	selection := []string{"--unit", "firmware", "-s", "@app:toolchain=" + producer.Name}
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
	runs := filepath.Join(project, "firmware", "runs")
	if _, err := os.Stat(runs); !os.IsNotExist(err) {
		t.Fatalf("assembly ran during inspect: %v", err)
	}
	check := func(marker string, count int) {
		t.Helper()
		run("build", "--install")
		got := demandFile(t, filepath.Join(project, "install", "bundle.img"))
		var image []byte
		for _, target := range loadBuildReport(t, project).Targets {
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
	source := filepath.Join(project, "app", "main.c")
	writeProjectFile(t, source, strings.Replace(string(demandFile(t, source)), "assembly-input-A", "assembly-input-B", 1))
	check("assembly-input-B", 2)

	t.Setenv("PATH", t.TempDir())
	for _, args := range [][]string{{"inspect"}, {"build", "--install"}} {
		stdout, stderr, code := runCLI(t, project, state, nil, append(args, selection...)...)
		if code == 0 || !strings.Contains(stderr, `unit "firmware"`) || !strings.Contains(stderr, toolchain.GetBuiltinHost().Tools.CC) {
			t.Fatalf("%v without a consumer compiler: exit %d\n%s\n%s", args, code, stdout, stderr)
		}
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
			SetBuildFunc(func(p *api.Package) error { return os.WriteFile(out, []byte(out), 0644) })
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
	for _, tc := range []struct{ name, declaration, command string }{
		{"callback-env", "", `ctx.Env()["CC"]`},
		{"callback-cc", "", `ctx.CC()`},
		{"captured-env", `captured := ctx.Env()["CC"]`, "captured"},
		{"opaque", "", fmt.Sprintf("%q", host.Tools.CC)},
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
		%s
		out := ctx.BuildPath("identity.txt")
		ctx.Target("probe").SetKind(api.TargetVoid).AddInputs("build.go").AddOutputs(out).SetInstall(true).
			SetBuildFunc(func(p *api.Package) error {
				data, err := exec.Command(%s, "--emit").Output()
				if err != nil { return err }
				return os.WriteFile(out, data, 0644)
			})
	})
}
`, tc.declaration, tc.command))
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
