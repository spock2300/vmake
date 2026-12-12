package main

import (
	"path/filepath"
	"testing"

	"github.com/spock2300/vmake/pkg/pipeline"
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
