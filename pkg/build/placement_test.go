package build

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestResolveTargetRejectsAPackageWithoutABuildDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "lib.c"), []byte("int lib(void){return 0;}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	lib := api.NewTargetRegistry().Target("lib").SetKind(api.TargetStatic).AddFiles("lib.c")
	graph, err := NewBuildGraph(map[string]map[string]*api.Target{"//p": {"lib": lib}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	dirs := map[string]*api.PkgDirs{"//p": {SourceDir: dir}}
	tc := toolchain.GetBuiltinHost()
	env := testBuildEnv(dirs, testBuildPackages(dirs), map[string]*toolchain.Toolchain{"//p": tc}, NewSession(nil), dir)
	job := testBuildJob(graph, tc, env, api.ResolveBuildAxes(nil), api.Platform{OS: runtime.GOOS}, false)
	if _, err := job.Run(); err == nil || !strings.Contains(err.Error(), "no absolute build directory") {
		t.Fatalf("BuildJob.Run err = %v, want a missing build directory diagnostic", err)
	}
}
