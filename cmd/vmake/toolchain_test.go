package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spock2300/vmake/internal/storage"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func writeFakeTool(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0755); err != nil {
		t.Fatal(err)
	}
}

func fakeToolName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func TestFormatToolchainTarget(t *testing.T) {
	for _, test := range []struct {
		tc   *toolchain.Toolchain
		want string
	}{
		{&toolchain.Toolchain{TargetOS: "none", TargetTriple: "arm-none-eabi"}, "none/arm-none-eabi"},
		{&toolchain.Toolchain{TargetOS: "linux"}, "linux"},
		{&toolchain.Toolchain{TargetTriple: "aarch64-linux-gnu"}, "aarch64-linux-gnu"},
		{&toolchain.Toolchain{}, ""},
	} {
		if got := formatToolchainTarget(test.tc); got != test.want {
			t.Errorf("formatToolchainTarget(%+v) = %q, want %q", test.tc, got, test.want)
		}
	}
}

func TestScriptToolLookupRejectsRelativePATH(t *testing.T) {
	project := canonicalTempDir(t)
	writeFakeTool(t, filepath.Join(project, "tools", fakeToolName("relativecc")))
	t.Setenv("PATH", "tools")
	writeCLIFiles(t, project, map[string]string{"build.go": `package main
import (
	"errors"
	"fmt"
	"os/exec"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.SetHostPackage(true) })
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("check").SetKind(api.TargetVoid).SetBuildFunc(func(_ *api.Package) error {
			path, err := toolchain.ResolveToolPath("relativecc", "")
			_, refErr := exec.LookPath("relativecc")
			if path != "" || err == nil || !errors.Is(err, errors.Unwrap(refErr)) { return fmt.Errorf("unexpected lookup: %q, %v", path, err) }
			return nil
		})
	})
}`})
	if out, err, code := runCLI(t, project, t.TempDir(), nil, "build"); code != 0 {
		t.Fatalf("build: %s\n%s", out, err)
	}
}

func TestShowAndDoctorToolPaths(t *testing.T) {
	for _, origin := range []string{"absolute", "PATH", "install"} {
		t.Run(origin, func(t *testing.T) {
			project, state, bin := canonicalTempDir(t), t.TempDir(), t.TempDir()
			t.Setenv("PATH", bin)
			t.Setenv("HOME", state)
			t.Setenv("USERPROFILE", state)
			writeCLIFiles(t, project, map[string]string{"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package){}`})
			tc := &toolchain.Toolchain{Name: "lookup-" + storage.OwnerKey(project)[:12]}
			tool := fakeToolName("crosscc")
			path := filepath.Join(bin, tool)
			if origin == "install" {
				tc.InstallPath = t.TempDir()
				path = filepath.Join(tc.InstallPath, "bin", tool)
			}
			writeFakeTool(t, path)
			if origin == "absolute" {
				tool = path
			}
			tc.Tools = toolchain.Tools{CC: tool, CXX: tool, LD: tool, AR: tool}
			if err := toolchain.GetManager().RegisterToolchain(tc.Name, tc); err != nil {
				t.Fatal(err)
			}
			run := func(code int, args ...string) string {
				t.Helper()
				out, err, got := runCLI(t, project, state, nil, args...)
				if got != code {
					t.Fatalf("%v: exit %d want %d\n%s%s", args, got, code, out, err)
				}
				return out + err
			}
			show := run(0, "toolchain", "show", tc.Name)
			if !strings.Contains(show, filepath.ToSlash(path)+" ["+origin+"]") || !strings.Contains(show, "(not configured)") || !strings.Contains(show, "All tools found") {
				t.Fatal(show)
			}
			doctor := run(0, "doctor", "--toolchain", tc.Name)
			if !strings.Contains(doctor, "CC="+filepath.ToSlash(path)) || !strings.Contains(doctor, `[warn] make "make"`) {
				t.Fatal(doctor)
			}
			if origin == "install" {
				writeFakeTool(t, filepath.Join(bin, fakeToolName("make")))
				if got := run(0, "toolchain", "show", tc.Name); !strings.Contains(got, filepath.ToSlash(filepath.Join(bin, fakeToolName("make")))+" [PATH]") {
					t.Fatal(got)
				}
				explicit := *tc
				explicit.Name += "-make"
				explicit.Tools.MAKE = "make"
				if err := toolchain.GetManager().RegisterToolchain(explicit.Name, &explicit); err != nil {
					t.Fatal(err)
				}
				if got := run(0, "toolchain", "show", explicit.Name); !strings.Contains(got, "make (not found:") || strings.Contains(got, "All tools found") {
					t.Fatal(got)
				}
				if got := run(1, "doctor", "--toolchain", explicit.Name); !strings.Contains(got, `[error] selected toolchain`) || !strings.Contains(got, `make "make"`) {
					t.Fatal(got)
				}
			}
		})
	}
}
