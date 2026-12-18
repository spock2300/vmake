package pipeline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/repo"
	"github.com/spock2300/vmake/pkg/resolver"
)

func TestManifestLocalProvenanceUsesProjectWorktrees(t *testing.T) {
	project := linkTestGitRepo(t, map[string]string{"build.go": "package main", "lib/build.go": "package main", "managed/build.go": "package main"})
	testGit(t, project, "tag", "project-v1")
	head, err := repo.GetCurrentCommit(project)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(project, "lib"))
	ctx := &RuntimeContext{Context: t.Context(), Paths: &Paths{ProjectDir: project, DepsDir: filepath.Join(project, ".vmake_deps")},
		DepGraph: &resolver.Graph{Packages: map[string]*resolver.PackageNode{}},
	}
	result := &BuildResult{PkgDirs: map[string]*api.PkgDirs{}}
	for _, rel := range []string{"", "lib", "managed", "nested"} {
		name, dir := "//"+rel, filepath.Join(project, rel)
		src := buildscript.NewSource(name, "build.go", dir, api.SourceLocal)
		ctx.DepGraph.Packages[name] = resolver.NewPackageNode(name, api.LocalContainerID, rel, resolver.SourceKindLocal, src, api.NewPackage())
		ctx.DepGraph.Order = append(ctx.DepGraph.Order, name)
		result.PkgDirs[name] = &api.PkgDirs{SourceDir: dir}
	}
	ctx.DepGraph.Packages["//managed"].Pkg.SetGit("fixture.git")
	nested := filepath.Join(project, "nested")
	if err := os.Mkdir(nested, 0755); err != nil {
		t.Fatal(err)
	}
	testGit(t, nested, "init", "-q")
	testGit(t, nested, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "commit", "-qm", "nested", "--allow-empty")
	testGit(t, nested, "tag", "nested-v1")
	nestedHead, err := repo.GetCurrentCommit(nested)
	if err != nil {
		t.Fatal(err)
	}
	managed := ctx.sourceStore().SourceDir("//managed")
	if err := os.MkdirAll(managed, 0755); err != nil {
		t.Fatal(err)
	}
	prefix := t.TempDir()
	check := func(wantManaged string) {
		t.Helper()
		if err := WriteManifest(ctx, result, prefix); err != nil {
			t.Fatal(err)
		}
		mf, err := LoadInstallManifest(filepath.Join(prefix, "manifest.json"))
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]InstallManifestEntry{}
		for _, e := range mf.Packages {
			got[e.Name] = e
		}
		for _, name := range []string{"//", "//lib"} {
			if e := got[name]; e.Ref != head || e.Version != "project-v1" {
				t.Errorf("%s = %+v, want project tag and HEAD", name, e)
			}
		}
		if e := got["//nested"]; e.Ref != nestedHead || e.Version != "nested-v1" {
			t.Errorf("nested entry = %+v", e)
		}
		if e := got["//managed"]; e.Path != "managed" || e.Ref != wantManaged {
			t.Errorf("managed source = %+v, want recipe path and ref %s", e, wantManaged)
		}
	}
	check("unknown")
	testGit(t, managed, "init", "-q")
	testGit(t, managed, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "commit", "-qm", "managed", "--allow-empty")
	managedHead, err := repo.GetCurrentCommit(managed)
	if err != nil {
		t.Fatal(err)
	}
	check(managedHead)
}

func TestManifestSkipsUnrestorableLocalEntries(t *testing.T) {
	project := canonicalTempDir(t)
	ctx := &RuntimeContext{Context: t.Context(), Paths: &Paths{ProjectDir: project}}
	mf := &InstallManifest{Packages: []InstallManifestEntry{
		{Name: "//linked", Source: "local", URL: "missing.git", Path: "../link", Linked: true, Ref: "stale"},
		{Name: "//unknown", Source: "local", Path: "../unknown", Ref: "unknown"},
		{Name: "//empty", Source: "local", Path: "../empty"},
	}}
	if err := CheckoutManifestLocals(ctx, mf); err != nil {
		t.Error(err)
	}
	for _, entry := range mf.Packages {
		if err := CheckoutManifestLocalEntry(project, nil, entry); err != nil {
			t.Error(err)
		}
	}
	mf.Packages = append(mf.Packages,
		InstallManifestEntry{Name: "//", Source: "local", Ref: "old"},
		InstallManifestEntry{Name: "local/sdk", Source: "native", Version: resolver.LocalPathVersion, Path: "sdk", Ref: "local-path"})
	lock := filepath.Join(project, "vmake.lock")
	if err := ImportManifestIntoLock(t.Context(), project, lock, mf); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(lock); !os.IsNotExist(err) {
		t.Errorf("local entries wrote a lock: %v", err)
	}
	if err := CheckoutManifestLocals(&RuntimeContext{}, mf); err == nil || !strings.Contains(err.Error(), "project root") {
		t.Errorf("missing project root = %v", err)
	}
}
