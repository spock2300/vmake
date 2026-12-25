package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/resolver"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func writeSessionProject(t *testing.T, dir string, withMarker bool) {
	t.Helper()
	if withMarker {
		writeExtensionFile(t, filepath.Join(dir, ".vmake", "config.json"), `{"version":"1"}`)
	}
	writeExtensionFile(t, filepath.Join(dir, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
}
`)
}

func TestInspectionMissingPackageIsResolutionFailure(t *testing.T) {
	dir := canonicalTempDir(t)
	writeCLIFiles(t, dir, map[string]string{"vmake.json": `{"roots":["//missing"]}`})
	_, failure := testApp(t).openInspection(inspectionRequest{project: projectOptions{root: dir}})
	if failure == nil || failure.Kind != pipeline.FailureResolve {
		t.Fatalf("failure = %#v", failure)
	}
}

func TestInspectionSessionRootsAreIndependent(t *testing.T) {
	t.Setenv("VMAKE_CACHE", t.TempDir())
	for _, name := range []string{"project-a", "project-b"} {
		dir := filepath.Join(canonicalTempDir(t), name)
		writeSessionProject(t, dir, false)
		root, err := resolveProjectRootFrom(dir, "")
		if err != nil {
			t.Fatalf("%s: resolveProjectRoot: %v", name, err)
		}
		if root != dir {
			t.Fatalf("%s: root = %q, want %q", name, root, dir)
		}
		session, failure := testApp(t).openInspection(inspectionRequest{project: projectOptions{root: root}})
		if failure != nil {
			t.Fatalf("%s: openInspection: %v", name, failure)
		}
		if session.ctx.WorkDir != dir {
			t.Errorf("%s: WorkDir = %q, want %q", name, session.ctx.WorkDir, dir)
		}
		session.Close()
	}
}

func TestResolveProjectRootRejectsShadowedRoot(t *testing.T) {
	outer := filepath.Join(t.TempDir(), "outer")
	writeSessionProject(t, outer, true)
	inner := filepath.Join(outer, "pkg")
	writeSessionProject(t, inner, true)
	if _, err := resolveProjectRootFrom(inner, ""); err == nil {
		t.Fatal("nested .vmake marker did not report the shadowed root")
	}
}

func TestOpenInspectionIsStatelessOnAppSession(t *testing.T) {
	dir := canonicalTempDir(t)
	writeSessionProject(t, dir, true)
	app := testApp(t)
	policy := resolver.LockPolicy{ReadOnly: true, ReadOnlyScripts: true}
	sess, failure := app.openInspection(inspectionRequest{
		project: projectOptions{root: dir, policy: &policy},
		quiet:   true,
	})
	if failure != nil {
		t.Fatalf("openInspection: %v", failure)
	}
	if app.session != nil {
		t.Fatalf("openInspection mutated app.session: %+v", app.session)
	}
	sess.Close()
	if app.session != nil {
		t.Fatalf("inspectionSession.Close mutated app.session: %+v", app.session)
	}
}

func TestNewAppIsolatesPerInvocationToolchainManager(t *testing.T) {
	mgrA := toolchain.BindNewManager()
	if err := mgrA.RegisterToolchain("custom-alpha", &toolchain.Toolchain{
		Name:        "custom-alpha",
		DisplayName: "Custom Alpha",
		Tools:       toolchain.Tools{CC: "cc", CXX: "c++", AR: "ar", LD: "cc"},
	}); err != nil {
		t.Fatal(err)
	}

	mgrB := toolchain.BindNewManager()
	if err := mgrB.RegisterToolchain("custom-beta", &toolchain.Toolchain{
		Name:        "custom-beta",
		DisplayName: "Custom Beta",
		Tools:       toolchain.Tools{CC: "cc", CXX: "c++", AR: "ar", LD: "cc"},
	}); err != nil {
		t.Fatal(err)
	}

	var outA, errA bytes.Buffer
	appA := NewApp(&outA, &errA, runEnv{VmakeDir: t.TempDir(), Toolchains: mgrA})
	if err := appA.execute([]string{"toolchain", "list"}); err != nil {
		t.Fatalf("appA toolchain list: %v (%s)", err, errA.String())
	}
	if !strings.Contains(outA.String(), "custom-alpha") || strings.Contains(outA.String(), "custom-beta") {
		t.Fatalf("appA output leaked toolchains: %s", outA.String())
	}

	var outB, errB bytes.Buffer
	appB := NewApp(&outB, &errB, runEnv{VmakeDir: t.TempDir(), Toolchains: mgrB})
	if err := appB.execute([]string{"toolchain", "list"}); err != nil {
		t.Fatalf("appB toolchain list: %v (%s)", err, errB.String())
	}
	if !strings.Contains(outB.String(), "custom-beta") || strings.Contains(outB.String(), "custom-alpha") {
		t.Fatalf("appB output leaked toolchains: %s", outB.String())
	}

	if _, err := toolchain.GetManager().GetToolchain("custom-alpha"); err == nil {
		t.Fatal("custom-alpha leaked into global toolchain.GetManager()")
	}
}
