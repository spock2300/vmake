package build

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestCollectDepArtifactsIsolatesTargetToHostBoundary(t *testing.T) {
	tools := toolchain.Tools{}
	for name, destination := range map[string]*string{"gcc": &tools.CC, "g++": &tools.CXX, "ar": &tools.AR} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("%s unavailable", name)
		}
		*destination = path
	}

	dir := t.TempDir()
	hostLibDir := filepath.Join(dir, "hostlib")
	hostToolDir := filepath.Join(dir, "hosttool")
	appDir := filepath.Join(dir, "app")

	writeAssemblyFixture(t, hostLibDir, "include/hostlib.h", "#define HOSTLIB_MAGIC 42\nint host_val(void);\n")
	writeAssemblyFixture(t, hostLibDir, "hostlib.c", "#include \"hostlib.h\"\nint host_val(void) { return HOSTLIB_MAGIC; }\n")
	writeAssemblyFixture(t, hostToolDir, "include/hosttool.h", "#define HOSTTOOL_PUBLIC 1\n")
	writeAssemblyFixture(t, hostToolDir, "tool.c", `
#include <stdio.h>
#include "hostlib.h"
#ifndef HOSTLIB_DEF
#error "HOSTLIB_DEF should propagate along host -> host edge"
#endif
int main(void) { printf("%d\n", host_val()); return 0; }
`)
	writeAssemblyFixture(t, appDir, "app.c", `
#include <stdio.h>
#ifdef HOSTTOOL_DEF
#error "HOSTTOOL_DEF leaked across target -> host boundary"
#endif
#ifdef HOSTLIB_DEF
#error "HOSTLIB_DEF leaked across target -> host boundary"
#endif
int main(void) { puts("app-ok"); return 0; }
`)

	hostLib := makeTargetWithDeps("hlib").
		SetKind(api.TargetStatic).
		AddFiles("hostlib.c").
		AddPublicIncludes("include").
		AddPublicDefines("HOSTLIB_DEF=1").
		AddPublicCFlags("-DHOSTLIB_CFLAG=1").
		AddPublicCxxFlags("-DHOSTLIB_CXXFLAG=1").
		AddPublicLdFlags("-Wl,--undefined=hostlib_only").
		AddPublicLinks("nonexistent_hostlib_link")

	// Clear bogus ld/link flags on hostLib when actually linking hostTool by putting
	// the bogus link/ldflag on hostTool (which is a static lib or binary that target depends on).
	hostLib.RemovePublicLdFlags("-Wl,--undefined=hostlib_only")
	hostLib.RemovePublicLinks("nonexistent_hostlib_link")

	hostTool := makeTargetWithDeps("htool", "//hostlib:hlib").
		SetKind(api.TargetStatic).
		AddFiles("tool.c").
		AddPublicIncludes("include").
		AddPublicDefines("HOSTTOOL_DEF=1").
		AddPublicCFlags("-DHOSTTOOL_CFLAG=1").
		AddPublicCxxFlags("-DHOSTTOOL_CXXFLAG=1").
		AddPublicLdFlags("-Wl,--no-such-host-flag").
		AddPublicLinks("nonexistent_hosttool_link")

	app := makeTargetWithDeps("app", "//hosttool:htool").
		SetKind(api.TargetBinary).
		AddFiles("app.c")

	targets := map[string]map[string]*api.Target{
		"//hostlib":  {"hlib": hostLib},
		"//hosttool": {"htool": hostTool},
		"//app":      {"app": app},
	}
	meta := map[string]PkgBuildMeta{
		"//hostlib":  {Container: "//", Host: true},
		"//hosttool": {Container: "//", Deps: []string{"//hostlib"}, Host: true},
		"//app":      {Container: "//", Deps: []string{"//hosttool"}},
	}

	graph, err := NewBuildGraph(targets, meta)
	if err != nil {
		t.Fatalf("NewBuildGraph: %v", err)
	}

	tc := &toolchain.Toolchain{Name: "host", Tools: tools}
	platform := api.Platform{OS: runtime.GOOS}
	dirs := map[string]*api.PkgDirs{
		"//hostlib":  {SourceDir: hostLibDir, BuildDir: filepath.Join(hostLibDir, "build")},
		"//hosttool": {SourceDir: hostToolDir, BuildDir: filepath.Join(hostToolDir, "build")},
		"//app":      {SourceDir: appDir, BuildDir: filepath.Join(appDir, "build")},
	}
	hostLibPkg := api.NewPackage().SetName("//hostlib")
	api.NewConfigContextWithPackage("//hostlib", hostLibPkg).SetHostPackage(true)
	hostToolPkg := api.NewPackage().SetName("//hosttool")
	api.NewConfigContextWithPackage("//hosttool", hostToolPkg).SetHostPackage(true)
	appPkg := api.NewPackage().SetName("//app")

	packages := map[string]*api.Package{
		"//hostlib":  hostLibPkg,
		"//hosttool": hostToolPkg,
		"//app":      appPkg,
	}
	env := testBuildEnv(dirs, packages, map[string]*toolchain.Toolchain{
		"//hostlib":  tc,
		"//hosttool": tc,
		"//app":      tc,
	}, NewSession(nil), dir)
	env.PackageSrcDirs = map[string]string{
		"//hostlib":  hostLibDir,
		"//hosttool": hostToolDir,
		"//app":      appDir,
	}
	env.PackagePlatforms = map[string]api.Platform{
		"//hostlib":  platform,
		"//hosttool": platform,
		"//app":      platform,
	}
	job := testBuildJob(graph, tc, env, api.ResolveBuildAxes(nil), platform, false)
	sched, err := job.Run()
	if err != nil {
		t.Fatalf("BuildJob.Run: %v", err)
	}

	// Verify resolved target for //app:app received no host link artifacts or Public* attrs.
	appNode, err := graph.GetNode("//app:app")
	if err != nil {
		t.Fatal(err)
	}
	resolvedApp, err := sched.resolveTarget(appNode)
	if err != nil {
		t.Fatalf("resolveTarget(//app:app): %v", err)
	}
	if len(resolvedApp.DepArtifacts) != 0 {
		t.Errorf("app DepArtifacts = %v, want empty across target -> host edge", resolvedApp.DepArtifacts)
	}
	if slices.Contains(resolvedApp.AllDefines, "HOSTTOOL_DEF=1") || slices.Contains(resolvedApp.AllDefines, "HOSTLIB_DEF=1") {
		t.Errorf("app AllDefines leaked host defines: %v", resolvedApp.AllDefines)
	}
	if slices.Contains(resolvedApp.AllCFlags, "-DHOSTTOOL_CFLAG=1") || slices.Contains(resolvedApp.AllCFlags, "-DHOSTLIB_CFLAG=1") {
		t.Errorf("app AllCFlags leaked host cflags: %v", resolvedApp.AllCFlags)
	}
	if slices.Contains(resolvedApp.AllCxxFlags, "-DHOSTTOOL_CXXFLAG=1") || slices.Contains(resolvedApp.AllCxxFlags, "-DHOSTLIB_CXXFLAG=1") {
		t.Errorf("app AllCxxFlags leaked host cxxflags: %v", resolvedApp.AllCxxFlags)
	}
	if slices.Contains(resolvedApp.AllLdFlags, "-Wl,--no-such-host-flag") {
		t.Errorf("app AllLdFlags leaked host ldflags: %v", resolvedApp.AllLdFlags)
	}
	if slices.Contains(resolvedApp.AllLinks, "nonexistent_hosttool_link") {
		t.Errorf("app AllLinks leaked host links: %v", resolvedApp.AllLinks)
	}
	for _, inc := range resolvedApp.AllIncludes {
		if inc == filepath.Join(hostToolDir, "include") || inc == filepath.Join(hostLibDir, "include") {
			t.Errorf("app AllIncludes leaked host include %q: %v", inc, resolvedApp.AllIncludes)
		}
	}

	// Verify host -> host edge still propagates artifacts and Public* attrs.
	hostToolNode, err := graph.GetNode("//hosttool:htool")
	if err != nil {
		t.Fatal(err)
	}
	resolvedHostTool, err := sched.resolveTarget(hostToolNode)
	if err != nil {
		t.Fatalf("resolveTarget(//hosttool:htool): %v", err)
	}
	if len(resolvedHostTool.DepArtifacts) != 1 {
		t.Errorf("hosttool DepArtifacts = %v, want 1 hostlib archive", resolvedHostTool.DepArtifacts)
	}
	if !slices.Contains(resolvedHostTool.AllDefines, "HOSTLIB_DEF=1") {
		t.Errorf("hosttool AllDefines = %v, want HOSTLIB_DEF=1", resolvedHostTool.AllDefines)
	}
	if !slices.Contains(resolvedHostTool.AllCFlags, "-DHOSTLIB_CFLAG=1") {
		t.Errorf("hosttool AllCFlags = %v, want -DHOSTLIB_CFLAG=1", resolvedHostTool.AllCFlags)
	}
}
