package build

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spock2300/vmake/internal/jsonio"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestPipelineUsesPackageToolchainAndCanonicalDependencyPaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell compiler wrapper")
	}
	for _, sameName := range []bool{false, true} {
		t.Run(map[bool]string{false: "different-names", true: "same-name-different-tools"}[sameName], func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			writeAssemblyFixture(t, dir, "lib.c", "int base(void) { return 1; }\n")
			writeAssemblyFixture(t, dir, "main.c", "#include <stdio.h>\nint base(void); int main(void) { printf(\"%d\\n\", base() + VALUE); return 0; }\n")
			library := makeTargetWithDeps("library").SetKind(api.TargetStatic).AddFiles("lib.c")
			app := makeTargetWithDeps("app", "//p:library").SetKind(api.TargetBinary).AddFiles("main.c")
			native := nativeTestScheduler(t, dir, library)
			alternate := *native.defaultProfile.toolchain
			if !sameName {
				alternate.Name += "-alternate"
			}
			wrapper := filepath.Join(dir, "compiler.sh")
			command := "#!/bin/sh\nexec '" + strings.ReplaceAll(alternate.Tools.CC, "'", "'\\''") + "' -DVALUE=41 \"$@\"\n"
			if err := os.WriteFile(wrapper, []byte(command), 0755); err != nil {
				t.Fatal(err)
			}
			alternate.Tools.CC = wrapper
			graph, err := NewBuildGraph(map[string]map[string]*api.Target{"//p": {"library": library}, "//q": {"app": app}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			dirs := map[string]*api.PkgDirs{
				"//p": {SourceDir: dir, BuildDir: filepath.Join(dir, "build-p")},
				"//q": {SourceDir: dir, BuildDir: filepath.Join(dir, "build-q")},
			}
			env := testBuildEnv(dirs, testBuildPackages(dirs), map[string]*toolchain.Toolchain{"//p": native.defaultProfile.toolchain, "//q": &alternate}, NewSession(nil), dir)
			job := testBuildJob(graph, native.defaultProfile.toolchain, env, api.ResolveBuildAxes(nil), api.Platform{OS: runtime.GOOS}, false)
			scheduler, err := job.Run()
			if err != nil {
				t.Fatal(err)
			}
			for _, fullName := range []string{"//p:library", "//q:app"} {
				if _, ok := env.Session.TargetPlacements()[fullName]; !ok {
					t.Fatalf("cross-toolchain target %s has no placement", fullName)
				}
			}
			statuses := make(map[string]string)
			for _, result := range env.Session.TargetResults() {
				statuses[result.Package+":"+result.Target] = result.Status
			}
			for _, fullName := range []string{"//p:library", "//q:app"} {
				if statuses[fullName] != TargetStatusBuilt {
					t.Fatalf("cross-toolchain status for %s = %+v", fullName, statuses)
				}
			}
			output := resolveWorkPath(dir, placementOutput(t, graph.Nodes["//q:app"].Target, scheduler.pkgInfo(graph.Nodes["//q:app"].PkgName), scheduler.targetOS(graph.Nodes["//q:app"].PkgName)))
			result, err := exec.Command(output).CombinedOutput()
			if err != nil || strings.TrimSpace(string(result)) != "42" {
				t.Fatalf("package compiler result %q: %v", result, err)
			}
			var commands []CompileCommand
			if err := jsonio.Load(filepath.Join(dir, "build", "compile_commands.json"), &commands); err != nil {
				t.Fatal(err)
			}
			if len(commands) != 2 {
				t.Fatalf("lost cross-toolchain compilation commands: %d", len(commands))
			}
		})
	}
}

func TestSessionRetainsFailuresAndDeduplicatesExecution(t *testing.T) {
	session := NewSession(nil)
	want := errors.New("external build failed")
	if err := session.ExecuteKeyed("key", "p:failure", func() error { return want }); !errors.Is(err, want) {
		t.Fatalf("first failure = %v", err)
	}
	if err := session.ExecuteKeyed("key", "p:failure", func() error { t.Fatal("failed target reran"); return nil }); !errors.Is(err, want) {
		t.Fatalf("cached failure = %v", err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- session.ExecuteKeyed("other", "p:shared", func() error {
			close(started)
			<-release
			return nil
		})
	}()
	<-started
	ran := false
	go func() {
		done <- session.ExecuteKeyed("other", "p:shared", func() error {
			ran = true
			return nil
		})
	}()
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("first shared run: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("second shared run: %v", err)
	}
	if ran {
		t.Fatal("deduplicated caller reran target")
	}
}
