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

func TestBuildJobResolvesDistinctPlatformGroups(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell tool probe")
	}
	dir := t.TempDir()
	probeLog := filepath.Join(dir, "probe.log")
	probe := filepath.Join(dir, "probe.sh")
	quoted := strings.ReplaceAll(probeLog, "'", "'\\''")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> '" + quoted + "'\nprintf 'fake version\\n'\n"
	if err := os.WriteFile(probe, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	tc := &toolchain.Toolchain{Name: "probe", Tools: toolchain.Tools{CC: probe, CXX: probe, AR: probe}}
	dirs := map[string]*api.PkgDirs{
		"p": {RecipeDir: filepath.Join(dir, "p"), BuildDir: filepath.Join(dir, "p", "build")},
		"q": {RecipeDir: filepath.Join(dir, "q"), BuildDir: filepath.Join(dir, "q", "build")},
	}
	packages := map[string]*api.Package{
		"p": api.NewPackage(),
		"q": api.NewPackage(),
	}
	targets := map[string]map[string]*api.Target{
		"p": {"p": makeTargetWithDeps("p").SetKind(api.TargetVoid)},
		"q": {"q": makeTargetWithDeps("q").SetKind(api.TargetVoid)},
	}
	graph, err := NewBuildGraph(targets, nil)
	if err != nil {
		t.Fatal(err)
	}
	env := testBuildEnv(dirs, packages, map[string]*toolchain.Toolchain{"p": tc, "q": tc}, NewSession(nil), dir)
	for name, platform := range map[string]api.Platform{"p": {OS: "linux"}, "q": {OS: "windows"}} {
		spec := env.Packages[name]
		spec.Platform = platform
		env.Packages[name] = spec
	}
	job := testBuildJob(graph, tc, env, api.ResolveBuildAxes(nil), api.Platform{OS: "none"}, false)
	sched, err := job.Run()
	if err != nil {
		t.Fatal(err)
	}
	if sched.profileFor("p") == sched.profileFor("q") {
		t.Fatal("distinct platform packages unexpectedly shared one toolProfile")
	}
	if sched.profileFor("p") == sched.defaultProfile || sched.profileFor("q") == sched.defaultProfile {
		t.Fatal("overridden platform packages unexpectedly reused defaultProfile")
	}
	data, err := os.ReadFile(probeLog)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(data), "--version"); got != 6 {
		t.Fatalf("tool probes = %d, want 6 (base plus two platform groups):\n%s", got, data)
	}
}

func TestBuildJobSingleSchedulerSharesCachesAcrossProfiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell compiler wrapper")
	}
	dir := t.TempDir()
	writeAssemblyFixture(t, dir, "host_tool.c", "int host_helper(void) { return 7; }\n")
	writeAssemblyFixture(t, dir, "app.c", "int main(void) { return 0; }\n")

	hostTarget := makeTargetWithDeps("htool").SetKind(api.TargetStatic).AddFiles("host_tool.c")
	appTarget := makeTargetWithDeps("app", "//host:htool").SetKind(api.TargetBinary).AddFiles("app.c")
	native := nativeTestScheduler(t, dir, makeTargetWithDeps("probe"))
	baseTC := native.defaultProfile.toolchain

	graph, err := NewBuildGraph(
		map[string]map[string]*api.Target{
			"//host": {"htool": hostTarget},
			"//app":  {"app": appTarget},
		},
		map[string]PkgBuildMeta{
			"//host": {Container: "//", Host: true},
			"//app":  {Container: "//", Deps: []string{"//host"}},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	genRuns := 0
	hostPkg := api.BindNewTestPackage("//host", "")
	hostPkg.OnBuild(func(ctx *api.BuildContext) {
		ctx.GenerateFile("gen.txt", func() ([]byte, error) {
			genRuns++
			return []byte("ok\n"), nil
		})
	})
	hostRes, err := api.BindEvalBuild(api.BindBuildInput{
		WorkDir: dir,
		Facts: api.BindPhaseFacts{
			Phase:     api.BindPhaseBuild,
			Name:      "//host",
			Package:   hostPkg,
			Dirs:      api.PkgDirs{RecipeDir: dir, BuildDir: filepath.Join(dir, "build-host")},
			Platform:  api.Platform{OS: runtime.GOOS},
			Toolchain: baseTC,
		},
	})
	if err != nil {
		t.Fatalf("BindEvalBuild: %v", err)
	}
	hostCtx := hostRes.Ctx
	dirs := map[string]*api.PkgDirs{
		"//host": {RecipeDir: dir, BuildDir: filepath.Join(dir, "build-host")},
		"//app":  {RecipeDir: dir, BuildDir: filepath.Join(dir, "build-app")},
	}
	env := testBuildEnv(dirs, testBuildPackages(dirs), map[string]*toolchain.Toolchain{
		"//host": baseTC,
		"//app":  baseTC,
	}, NewSession(nil), dir)
	hostSpec := env.Packages["//host"]
	hostSpec.BuildCtx = hostCtx
	hostSpec.Host = true
	env.Packages["//host"] = hostSpec

	job := testBuildJob(graph, baseTC, env, api.ResolveBuildAxes(nil), api.Platform{OS: runtime.GOOS}, false)
	sched, err := job.Run()
	if err != nil {
		t.Fatalf("BuildJob.Run: %v", err)
	}
	if genRuns != 1 {
		t.Fatalf("host package generator ran %d times, want 1", genRuns)
	}
	if sched.profileFor("//host") == sched.profileFor("//app") {
		t.Fatal("host and target packages must use distinct toolProfiles")
	}
	if len(sched.ccWriter.commands) != 2 {
		t.Fatalf("single scheduler recorded %d compile commands, want 2", len(sched.ccWriter.commands))
	}
	if !sched.pkgGenerated["//host"] || !sched.pkgGenerated["//app"] {
		t.Fatalf("single scheduler pkgGenerated = %v, want both packages marked", sched.pkgGenerated)
	}
}
