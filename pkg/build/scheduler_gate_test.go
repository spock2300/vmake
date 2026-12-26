package build

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spock2300/vmake/pkg/api"
)

func TestCompileExecutionSharesSchedulerWorkers(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a1.c", "a2.c", "b1.c", "b2.c"} {
		writeAssemblyFixture(t, dir, name, "int x(void) { return 1; }\n")
	}
	a := makeTargetWithDeps("a").SetKind(api.TargetStatic).AddFiles("a1.c", "a2.c")
	b := makeTargetWithDeps("b").SetKind(api.TargetStatic).AddFiles("b1.c", "b2.c")
	graph, err := NewBuildGraph(makeTargets("p", a, b), nil)
	if err != nil {
		t.Fatal(err)
	}
	dirs := api.PkgDirs{SourceDir: dir, BuildDir: filepath.Join(dir, "build")}
	s := makeTestScheduler(testSchedulerSpec{
		Graph:      graph,
		Platform:   api.Platform{OS: runtime.GOOS},
		Tools:      &ResolvedTools{CC: "cc", CXX: "c++", AR: "ar"},
		Packages:   map[string]PackageSpec{"p": {Pkg: api.BindNewTestPackage("p", ""), Layout: &PackageLayout{Dirs: dirs, BuildKey: "k", Ready: true}}},
		RootDir:    dir,
		NumWorkers: 2,
	})
	var active, peak atomic.Int32
	if s.defaultProfile == nil || s.defaultProfile.compiler == nil || s.defaultProfile.linker == nil {
		t.Fatal("test scheduler has no default tool profile")
	}
	s.defaultProfile.compiler.run = func(name, workDir string, args ...string) ([]byte, error) {
		cur := active.Add(1)
		for {
			old := peak.Load()
			if cur <= old || peak.CompareAndSwap(old, cur) {
				break
			}
		}
		defer active.Add(-1)
		time.Sleep(40 * time.Millisecond)
		output, dep := "", ""
		for i := 0; i+1 < len(args); i++ {
			switch args[i] {
			case "-o":
				output = args[i+1]
			case "-MF":
				dep = args[i+1]
			}
		}
		if dep != "" {
			if err := os.MkdirAll(filepath.Dir(resolveWorkPath(workDir, dep)), 0755); err != nil {
				return nil, err
			}
			if err := os.WriteFile(resolveWorkPath(workDir, dep), []byte(resolveWorkPath(workDir, output)+":\n"), 0644); err != nil {
				return nil, err
			}
		}
		if output != "" {
			if err := os.MkdirAll(filepath.Dir(resolveWorkPath(workDir, output)), 0755); err != nil {
				return nil, err
			}
			if err := os.WriteFile(resolveWorkPath(workDir, output), []byte("object"), 0644); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}
	s.defaultProfile.linker.run = func(name, workDir string, args ...string) ([]byte, error) {
		if len(args) > 1 && !strings.HasPrefix(args[1], "-") {
			out := resolveWorkPath(workDir, args[1])
			if err := os.MkdirAll(filepath.Dir(out), 0755); err != nil {
				return nil, err
			}
			if err := os.WriteFile(out, []byte("archive"), 0644); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}
	if err := s.BuildAll(); err != nil {
		t.Fatal(err)
	}
	if got := peak.Load(); got > 2 {
		t.Fatalf("peak concurrent compiles = %d, want <= 2", got)
	}
}
