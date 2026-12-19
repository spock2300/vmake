package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/lockfile"
	"github.com/spock2300/vmake/pkg/repo"
	"github.com/spock2300/vmake/pkg/resolver"
)

func TestManifestEntryAndPathHelpers(t *testing.T) {
	base := canonicalTempDir(t)
	modDir := filepath.Join(base, "mod")
	if err := os.MkdirAll(modDir, 0755); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(base, "file")
	if err := os.WriteFile(filePath, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	pathEntry := InstallManifestEntry{Name: "native/mod", Source: "native", Version: resolver.LocalPathVersion, Path: "mod"}
	if !pathEntry.isPathModule() {
		t.Fatal("path module entry not detected")
	}
	for _, entry := range []InstallManifestEntry{
		{Name: "native/mod", Source: "native", Version: resolver.LocalPathVersion, Path: "mod", URL: "u"},
		{Name: "native/mod", Source: "native", Version: "1.0.0", Path: "mod"},
		{Name: "//", Source: "local", Version: resolver.LocalPathVersion, Path: "."},
	} {
		if entry.isPathModule() {
			t.Errorf("not a path module: %+v", entry)
		}
	}
	if _, _, err := (InstallManifestEntry{}).pathModuleDir(base); err == nil || !strings.Contains(err.Error(), "no recorded directory") {
		t.Fatalf("missing path module dir = %v", err)
	}
	if _, _, err := (InstallManifestEntry{Name: "x", Path: "missing"}).pathModuleDir(base); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("missing dir = %v", err)
	}
	if _, _, err := (InstallManifestEntry{Name: "x", Path: "file"}).pathModuleDir(base); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("file module dir = %v", err)
	}
	if dir, info, err := pathEntry.pathModuleDir(base); err != nil || dir != modDir || !info.IsDir() {
		t.Fatalf("relative path module dir = %q %v %v", dir, info, err)
	}
	if dir, _, err := (InstallManifestEntry{Name: "x", Path: modDir}).pathModuleDir(base); err != nil || dir != modDir {
		t.Fatalf("absolute path module dir = %q %v", dir, err)
	}

	if got := formatManifestRef("abcdef123456"); got != "abcdef123456" {
		t.Fatalf("short ref = %q", got)
	}
	full := strings.Repeat("a", 40)
	if got := formatManifestRef(full); got != strings.Repeat("a", 12)+"..." {
		t.Fatalf("full ref = %q", got)
	}

	container := &resolver.ContainerNode{ID: "native/root", Kind: resolver.SourceKindNative, Version: "1.0.0", URL: "u", Versions: map[string]string{"1.0.0": "v1.0.0"}}
	if entry := manifestEntryForContainer(base, container); entry.Ref != "v1.0.0" || entry.Path != "" {
		t.Fatalf("container tag entry = %+v", entry)
	}
	container.Versions = nil
	container.Commit = "deadbeef"
	if entry := manifestEntryForContainer(base, container); entry.Ref != "deadbeef" {
		t.Fatalf("container commit entry = %+v", entry)
	}
	container.Link = &buildscript.SourceLink{Path: "/linked", Commit: "linkedcommit"}
	if entry := manifestEntryForContainer(base, container); !entry.Linked || entry.LinkPath != "/linked" || entry.Ref != "linkedcommit" || entry.Version != resolver.LocalLinkVersion {
		t.Fatalf("linked container entry = %+v", entry)
	}
	container.Link = nil
	container.LocalPath = true
	container.Dir = modDir
	if entry := manifestEntryForContainer(base, container); entry.Path != "mod" || entry.Ref != "deadbeef" {
		t.Fatalf("local path container entry = %+v", entry)
	}

	if got := firstGitURL(nil); got != "" {
		t.Fatalf("firstGitURL(nil) = %q", got)
	}
	if got := firstGitURL(&resolver.PackageNode{}); got != "" {
		t.Fatalf("firstGitURL(no pkg) = %q", got)
	}
	pkg := api.NewPackage().SetGit("one.git", "two.git")
	if got := firstGitURL(&resolver.PackageNode{Pkg: pkg}); got != "one.git" {
		t.Fatalf("firstGitURL = %q", got)
	}
	fakeNode := &resolver.PackageNode{Source: &buildscript.Source{Link: &buildscript.SourceLink{LocalSource: true, Path: "/linked", Commit: "c"}}}
	entry := InstallManifestEntry{}
	if !applyManifestLocalSourceLink(&entry, fakeNode, true) || !entry.Linked || entry.Version != resolver.LocalLinkVersion || entry.Ref != "c" {
		t.Fatalf("local source link entry = %+v", entry)
	}
	entry = InstallManifestEntry{}
	if applyManifestLocalSourceLink(&entry, &resolver.PackageNode{}, true) {
		t.Fatal("non-link node treated as local source link")
	}

	if _, err := ManifestProjectDir(nil); err == nil || !strings.Contains(err.Error(), "explicit project root") {
		t.Fatalf("ManifestProjectDir(nil) = %v", err)
	}
	ctx := &RuntimeContext{Paths: &Paths{ProjectDir: base}}
	if got, err := ManifestProjectDir(ctx); err != nil || got != base {
		t.Fatalf("ManifestProjectDir Paths = %q %v", got, err)
	}
	ctx = &RuntimeContext{WorkDir: base}
	if got, err := ManifestProjectDir(ctx); err != nil || got != base {
		t.Fatalf("ManifestProjectDir WorkDir = %q %v", got, err)
	}

	for _, tc := range []struct {
		project, entry, want string
	}{
		{"", "x", "explicit project root"},
		{base, "", "empty"},
		{base, "   ", "empty"},
		{base, filepath.Join(base, "x"), "relative"},
		{base, "../escape", "escapes"},
	} {
		if _, err := ResolveManifestEntryPath(tc.project, tc.entry); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("ResolveManifestEntryPath(%q,%q) = %v, want %q", tc.project, tc.entry, err, tc.want)
		}
	}
	if got, err := ResolveManifestEntryPath(base, "sub/../mod"); err != nil || got != modDir {
		t.Fatalf("ResolveManifestEntryPath inside = %q %v", got, err)
	}

	if got := localManifestNode(nil, "//"); got != nil {
		t.Fatalf("localManifestNode(nil) = %v", got)
	}
	graphCtx := &RuntimeContext{DepGraph: &resolver.Graph{Packages: map[string]*resolver.PackageNode{"//": {ID: "//"}}}}
	if got := localManifestNode(graphCtx, "//"); got != nil {
		t.Fatalf("node without Pkg returned %v", got)
	}
	node := &resolver.PackageNode{ID: "//", Pkg: api.NewPackage()}
	graphCtx.DepGraph.Packages["//"] = node
	if got := localManifestNode(graphCtx, "//"); got != node {
		t.Fatalf("localManifestNode = %v", got)
	}
}

func TestManifestMetadataGuardsAndLoad(t *testing.T) {
	prefix := canonicalTempDir(t)
	guard, err := installMetadataGuard(prefix)
	if err != nil {
		t.Fatal(err)
	}
	if err := guard(filepath.Join(prefix, "bin", "app")); err != nil {
		t.Fatalf("normal destination rejected: %v", err)
	}
	manifest := filepath.Join(prefix, "manifest.json")
	if err := os.WriteFile(manifest, []byte("{}"), 0644); err != nil {
		t.Fatal(err)
	}
	guard, err = installMetadataGuard(prefix)
	if err != nil {
		t.Fatal(err)
	}
	if err := guard(manifest); err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("reserved manifest destination = %v", err)
	}
	if err := guard(filepath.Join(manifest, "child")); err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("reserved manifest child = %v", err)
	}
	alias := filepath.Join(prefix, "alias.json")
	if err := os.Link(manifest, alias); err != nil {
		t.Fatalf("hardlink: %v", err)
	} else if err := guard(alias); err == nil || !strings.Contains(err.Error(), "aliases reserved") {
		t.Fatalf("hardlink alias = %v", err)
	}
	if err := checkInstallMetadata(prefix, []build.InstalledFile{{Destination: filepath.Join(prefix, "bin", "app")}}); err != nil {
		t.Fatalf("checkInstallMetadata normal = %v", err)
	}

	if err := os.Remove(manifest); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(manifest, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := installMetadataGuard(prefix); err == nil || !strings.Contains(err.Error(), "must be a regular file") {
		t.Fatalf("directory metadata guard = %v", err)
	}
	if err := os.RemoveAll(manifest); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(prefix, InstallOwnershipMarker)
	if err := os.WriteFile(marker, []byte("vmake\n"), 0644); err != nil {
		t.Fatal(err)
	}
	guard, err = installMetadataGuard(prefix)
	if err != nil {
		t.Fatal(err)
	}
	if err := guard(filepath.Join(prefix, "sub", "file")); err != nil {
		t.Fatalf("guard with marker = %v", err)
	}
	if err := checkInstallMetadata(prefix, []build.InstalledFile{{Destination: marker}}); err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("checkInstallMetadata reserved = %v", err)
	}

	if _, err := LoadInstallManifest(filepath.Join(prefix, "missing.json")); err == nil {
		t.Fatal("LoadInstallManifest accepted a missing file")
	}
	if err := os.WriteFile(manifest, []byte("{bad"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadInstallManifest(manifest); err == nil {
		t.Fatal("LoadInstallManifest accepted malformed JSON")
	}
	if err := os.WriteFile(manifest, []byte(`{"packages":[{"name":"//","source":"local"}]}`), 0644); err != nil {
		t.Fatal(err)
	}
	if mf, err := LoadInstallManifest(manifest); err != nil || len(mf.Packages) != 1 {
		t.Fatalf("LoadInstallManifest = %+v, %v", mf, err)
	}
}

func TestWriteManifestShapes(t *testing.T) {
	project := linkTestGitRepo(t, map[string]string{"build.go": "package main\n", "linked/build.go": "package main\n"})
	linkHead, err := repo.GetCurrentCommit(project)
	if err != nil {
		t.Fatal(err)
	}
	testGit(t, project, "tag", "proj-v1")
	ctx := &RuntimeContext{
		Context:  context.Background(),
		Paths:    &Paths{ProjectDir: project, DepsDir: filepath.Join(project, ".vmake_deps")},
		DepGraph: &resolver.Graph{Packages: map[string]*resolver.PackageNode{}, Containers: map[string]*resolver.ContainerNode{}},
		Lock:     lockfile.New(),
	}
	ctx.Lock.SetSource("repo/mod", &lockfile.LockedSource{Version: "1.0.0", Commit: "lockedcommit"})
	ctx.Lock.SetSource("script/helper", &lockfile.LockedSource{Version: "0.1.0", Commit: "scriptcommit"})
	local := &resolver.PackageNode{
		ID: "//", Container: api.LocalContainerID, RelPath: "", Kind: resolver.SourceKindLocal,
		Source: buildscript.NewSource("//", filepath.Join(project, "build.go"), project, api.SourceLocal), Pkg: api.NewPackage(),
	}
	linked := &resolver.PackageNode{
		ID: "//linked", Container: api.LocalContainerID, RelPath: "linked", Kind: resolver.SourceKindLocal,
		Source: &buildscript.Source{
			Name: "//linked", Dir: filepath.Join(project, "linked"), Origin: api.SourceLocal,
			Link: &buildscript.SourceLink{LocalSource: true, Path: "/linked", Commit: linkHead},
		},
		Pkg: api.NewPackage(),
	}
	native := &resolver.PackageNode{
		ID: "repo/mod", Container: "repo", RelPath: "mod", Kind: resolver.SourceKindNative,
		Source: buildscript.NewSource("repo/mod", filepath.Join(project, "repo", "build.go"), filepath.Join(project, "repo"), api.SourceRemote),
		Pkg:    api.NewPackage().SetGit("https://example.invalid/repo.git"),
	}
	scriptHelper := &resolver.PackageNode{
		ID: "//", Container: api.LocalContainerID, RelPath: "", Kind: resolver.SourceKindLocal,
		Source:           buildscript.NewSource("//", filepath.Join(project, "build.go"), project, api.SourceLocal),
		Pkg:              api.NewPackage(),
		ScriptContainers: []string{"script/helper"},
	}
	registry := &resolver.PackageNode{
		ID: "official/reg", Container: "official/reg", Kind: resolver.SourceKindRegistry,
		Source: buildscript.NewSource("official/reg", filepath.Join(project, "reg", "build.go"), filepath.Join(project, "reg"), api.SourceRemote),
		Pkg:    api.NewPackage().SetGit("https://example.invalid/reg.git").SetVersions(map[string]string{"2.0.0": "v2.0.0"}),
	}
	ctx.DepGraph.Order = []string{"//", "//linked", "repo/mod", "official/reg"}
	ctx.DepGraph.Packages["//"] = scriptHelper
	ctx.DepGraph.Packages["//linked"] = linked
	ctx.DepGraph.Packages["repo/mod"] = native
	ctx.DepGraph.Packages["official/reg"] = registry
	ctx.DepGraph.Containers["repo"] = &resolver.ContainerNode{ID: "repo", Kind: resolver.SourceKindNative, URL: "https://example.invalid/repo.git", Version: "1.0.0"}
	ctx.DepGraph.Containers["script/helper"] = &resolver.ContainerNode{ID: "script/helper", Kind: resolver.SourceKindNative, URL: "file:///script.git", Version: "0.1.0", Commit: "scriptcommit"}
	_ = local

	result := &BuildResult{
		PkgDirs: map[string]*api.PkgDirs{
			"//":       {SourceDir: project},
			"//linked": {SourceDir: filepath.Join(project, "linked")},
			"repo/mod": {SourceDir: filepath.Join(project, "repo")},
		},
		InstalledPkgs: map[string]*api.InstalledPackage{
			"official/reg": {Name: "official/reg", Version: "2.0.0"},
		},
		TcName: "host", Axes: api.BuildAxes{Optimization: "2", DebugInfo: true, Assertions: false},
	}
	prefix := canonicalTempDir(t)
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
	if e := got["//"]; e.Ref != linkHead || e.Version != "proj-v1" || e.Path != "." {
		t.Fatalf("local entry = %+v", e)
	}
	if e := got["//linked"]; !e.Linked || e.LinkPath != "/linked" || e.Version != resolver.LocalLinkVersion || e.Ref != linkHead {
		t.Fatalf("linked entry = %+v", e)
	}
	if e := got["repo/mod"]; e.Source != "git" || e.Ref != "lockedcommit" || e.Version != "1.0.0" {
		t.Fatalf("native own-git entry = %+v", e)
	}
	if e := got["repo"]; e.Source != "native" || e.Ref != "" {
		t.Fatalf("native container entry = %+v", e)
	}
	if e := got["script/helper"]; e.Source != "native" || e.Ref != "scriptcommit" {
		t.Fatalf("script container entry = %+v", e)
	}
	if e := got["official/reg"]; e.Source != "registry" || e.Ref != "v2.0.0" || e.Version != "2.0.0" {
		t.Fatalf("registry entry = %+v", e)
	}
	if mf.Toolchain != "host" || mf.Optimization != "2" || !mf.DebugInfo || mf.Assertions {
		t.Fatalf("manifest build axes = %+v", mf)
	}

	multi := *result
	multi.MultiUnit = true
	multi.InstallFiles = []build.InstalledFile{
		{Package: "//", Target: "app", Unit: "app"},
		{Package: "//", Target: "app", Units: []string{"boot"}},
		{Package: "", Target: "x"},
	}
	multi.Units = []UnitBuildResult{{Name: "app", Install: true, TcName: "host", Axes: api.BuildAxes{Optimization: "0"}, Roots: []string{"//"}, DependsOn: []string{"boot"}}, {Name: "skip"}}
	if err := WriteManifest(ctx, &multi, prefix); err != nil {
		t.Fatal(err)
	}
	mf, err = LoadInstallManifest(filepath.Join(prefix, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(mf.Units) != 2 || mf.Units[0].Name != "app" || !mf.Units[0].Install || len(mf.Units[0].Roots) != 1 {
		t.Fatalf("multi-unit manifest units = %+v", mf.Units)
	}
	for _, e := range mf.Packages {
		if e.Name == "//" && strings.Join(e.Units, ",") != "app,boot" {
			t.Fatalf("unit attribution = %+v", e.Units)
		}
	}
}

func TestImportManifestIntoLockPaths(t *testing.T) {
	repoDir := initGitRepo(t, map[string]string{"file.txt": "v1"})
	testGit(t, repoDir, "tag", "v1.0.0")
	head, err := repo.GetCurrentCommit(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	project := canonicalTempDir(t)
	if err := os.WriteFile(filepath.Join(project, ".vmake", "local.json"), []byte("{bad"), 0644); err != nil {
		if os.IsNotExist(err) {
			if err := os.MkdirAll(filepath.Join(project, ".vmake"), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(project, ".vmake", "local.json"), []byte("{bad"), 0644); err != nil {
				t.Fatal(err)
			}
		} else {
			t.Fatal(err)
		}
	}
	mf := &InstallManifest{Packages: []InstallManifestEntry{{Name: "official/x", Source: "registry", URL: repoDir, Ref: "v1.0.0"}}}
	if err := ImportManifestIntoLock(context.Background(), project, filepath.Join(project, ".vmake", "vmake.lock"), mf); err == nil {
		t.Fatal("ImportManifestIntoLock accepted invalid local.json")
	}
	if err := os.WriteFile(filepath.Join(project, ".vmake", "local.json"), []byte(`{"version":"1","links":{"native/skip":"/tmp/skip"}}`), 0644); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(project, ".vmake", "vmake.lock")
	mf = &InstallManifest{Packages: []InstallManifestEntry{
		{Name: "//linked", Source: "local", Linked: true, URL: repoDir, Ref: "v1.0.0"},
		{Name: "path/mod", Source: "native", Version: resolver.LocalPathVersion, Path: "mod", Ref: "local-path"},
		{Name: "//unknown", Source: "local", Ref: "unknown"},
		{Name: "//empty", Source: "local"},
		{Name: "native/skip", Source: "native", URL: repoDir, Ref: "v1.0.0"},
		{Name: "native/lib", Source: "native", URL: repoDir, Version: "1.0.0", Ref: "v1.0.0"},
		{Name: "//managed", Source: "git", URL: repoDir, Version: "1.1.0", Ref: "v1.0.0"},
		{Name: "official/pkg", Source: "registry", URL: repoDir, Version: "2.0.0", Ref: "v1.0.0"},
		{Name: "official/veronly", Source: "registry", URL: repoDir, Version: "v1.0.0"},
		{Name: "official/commitonly", Source: "registry", URL: repoDir, Ref: head},
		{Name: "official/emptyref", Source: "registry", URL: repoDir},
	}}
	if err := ImportManifestIntoLock(context.Background(), project, lockPath, mf); err != nil {
		t.Fatal(err)
	}
	lock, err := lockfile.Load(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := lock.GetContainer("native/lib"); !ok || c.Commit != head || c.Version != "1.0.0" || c.Source != "native" {
		t.Fatalf("native lock container = %+v, %v", c, ok)
	}
	if s, ok := lock.GetSource("//managed"); !ok || s.Commit != head || s.Version != "1.1.0" || s.URL != repoDir {
		t.Fatalf("git lock source = %+v, %v", s, ok)
	}
	if s, ok := lock.GetSource("official/pkg"); !ok || s.Commit != head || s.Version != "2.0.0" {
		t.Fatalf("registry lock source = %+v, %v", s, ok)
	}
	if s, ok := lock.GetSource("official/veronly"); !ok || s.Version != "v1.0.0" {
		t.Fatalf("version-only lock source = %+v, %v", s, ok)
	}
	if s, ok := lock.GetSource("official/commitonly"); !ok || s.Commit != head || s.Version != "" {
		t.Fatalf("commit-only lock source = %+v, %v", s, ok)
	}
	if _, ok := lock.GetContainer("native/skip"); ok {
		t.Fatal("linked repository was imported into lock")
	}

	missingURL := &InstallManifest{Packages: []InstallManifestEntry{{Name: "official/bad", Source: "registry", Ref: "v1.0.0"}}}
	if err := ImportManifestIntoLock(context.Background(), project, filepath.Join(project, "bad.lock"), missingURL); err == nil || !strings.Contains(err.Error(), "has no URL") {
		t.Fatalf("missing URL import = %v", err)
	}
	badRef := &InstallManifest{Packages: []InstallManifestEntry{{Name: "official/bad", Source: "registry", URL: repoDir, Ref: "does-not-exist"}}}
	if err := ImportManifestIntoLock(context.Background(), project, filepath.Join(project, "bad.lock"), badRef); err == nil || !strings.Contains(err.Error(), "resolve commit") {
		t.Fatalf("bad ref import = %v", err)
	}
	noop := &InstallManifest{Packages: []InstallManifestEntry{{Name: "//empty", Source: "local"}}}
	noopLock := filepath.Join(project, "noop.lock")
	if err := ImportManifestIntoLock(context.Background(), project, noopLock, noop); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(noopLock); !os.IsNotExist(err) {
		t.Fatalf("no-op import wrote lock: %v", err)
	}
}

func TestCheckoutManifestLocalsVariants(t *testing.T) {
	project := initGitRepo(t, map[string]string{"build.go": "package main\n", "file.txt": "v1"})
	modDir := filepath.Join(project, "mod")
	otherDir := filepath.Join(project, "other")
	if err := os.MkdirAll(modDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(otherDir, 0755); err != nil {
		t.Fatal(err)
	}
	head1, err := repo.GetCurrentCommit(project)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "file.txt"), []byte("v2"), 0644); err != nil {
		t.Fatal(err)
	}
	testGit(t, project, "commit", "-qam", "v2")

	makeCtx := func(packages map[string]*resolver.PackageNode, containers map[string]*resolver.ContainerNode) *RuntimeContext {
		return &RuntimeContext{
			Context:  context.Background(),
			Paths:    &Paths{ProjectDir: project},
			DepGraph: &resolver.Graph{Packages: packages, Containers: containers},
		}
	}
	pathEntry := func(name string) InstallManifestEntry {
		return InstallManifestEntry{Name: name, Source: "native", Version: resolver.LocalPathVersion, Path: "mod", Ref: "local-path"}
	}
	if err := CheckoutManifestLocals(makeCtx(nil, map[string]*resolver.ContainerNode{}), &InstallManifest{Packages: []InstallManifestEntry{pathEntry("path/mod")}}); err == nil || !strings.Contains(err.Error(), "not a path module") {
		t.Fatalf("path module without container = %v", err)
	}
	nonPath := &resolver.ContainerNode{ID: "path/mod", Kind: resolver.SourceKindNative}
	if err := CheckoutManifestLocals(makeCtx(nil, map[string]*resolver.ContainerNode{"path/mod": nonPath}), &InstallManifest{Packages: []InstallManifestEntry{pathEntry("path/mod")}}); err == nil || !strings.Contains(err.Error(), "not a path module") {
		t.Fatalf("non-path container = %v", err)
	}
	missingDir := &resolver.ContainerNode{ID: "path/mod", Kind: resolver.SourceKindNative, LocalPath: true, Dir: modDir}
	badPath := pathEntry("path/mod")
	badPath.Path = "missing"
	if err := CheckoutManifestLocals(makeCtx(nil, map[string]*resolver.ContainerNode{"path/mod": missingDir}), &InstallManifest{Packages: []InstallManifestEntry{badPath}}); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("missing path module dir = %v", err)
	}
	mismatch := &resolver.ContainerNode{ID: "path/mod", Kind: resolver.SourceKindNative, LocalPath: true, Dir: otherDir}
	if err := CheckoutManifestLocals(makeCtx(nil, map[string]*resolver.ContainerNode{"path/mod": mismatch}), &InstallManifest{Packages: []InstallManifestEntry{pathEntry("path/mod")}}); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("mismatched path module = %v", err)
	}
	linkedPath := &resolver.ContainerNode{ID: "path/mod", Kind: resolver.SourceKindNative, LocalPath: true, Dir: modDir, Link: &buildscript.SourceLink{Path: modDir, Commit: "c"}}
	if err := CheckoutManifestLocals(makeCtx(nil, map[string]*resolver.ContainerNode{"path/mod": linkedPath}), &InstallManifest{Packages: []InstallManifestEntry{pathEntry("path/mod")}}); err != nil {
		t.Fatalf("linked path module = %v", err)
	}
	okPath := &resolver.ContainerNode{ID: "path/mod", Kind: resolver.SourceKindNative, LocalPath: true, Dir: modDir}
	if err := CheckoutManifestLocals(makeCtx(nil, map[string]*resolver.ContainerNode{"path/mod": okPath}), &InstallManifest{Packages: []InstallManifestEntry{pathEntry("path/mod")}}); err != nil {
		t.Fatalf("matching path module = %v", err)
	}

	localEntry := InstallManifestEntry{Name: "//", Source: "local", Path: ".", Ref: head1}
	if err := CheckoutManifestLocals(makeCtx(map[string]*resolver.PackageNode{}, map[string]*resolver.ContainerNode{}), &InstallManifest{Packages: []InstallManifestEntry{localEntry}}); err == nil || !strings.Contains(err.Error(), "not found in the project graph") {
		t.Fatalf("missing local node = %v", err)
	}
	nonLocal := &resolver.PackageNode{ID: "//", Kind: resolver.SourceKindNative, Pkg: api.NewPackage()}
	if err := CheckoutManifestLocals(makeCtx(map[string]*resolver.PackageNode{"//": nonLocal}, nil), &InstallManifest{Packages: []InstallManifestEntry{localEntry}}); err == nil || !strings.Contains(err.Error(), "not a local package") {
		t.Fatalf("non-local node = %v", err)
	}
	managed := &resolver.PackageNode{ID: "//", Kind: resolver.SourceKindLocal, Pkg: api.NewPackage().SetGit("u"), Source: buildscript.NewSource("//", filepath.Join(project, "build.go"), project, api.SourceLocal)}
	if err := CheckoutManifestLocals(makeCtx(map[string]*resolver.PackageNode{"//": managed}, nil), &InstallManifest{Packages: []InstallManifestEntry{localEntry}}); err != nil {
		t.Fatalf("managed local checkout = %v", err)
	}
	noSource := &resolver.PackageNode{ID: "//", Kind: resolver.SourceKindLocal, Pkg: api.NewPackage()}
	if err := CheckoutManifestLocals(makeCtx(map[string]*resolver.PackageNode{"//": noSource}, nil), &InstallManifest{Packages: []InstallManifestEntry{localEntry}}); err == nil || !strings.Contains(err.Error(), "no source directory") {
		t.Fatalf("no source directory = %v", err)
	}
	mismatchNode := &resolver.PackageNode{ID: "//", Kind: resolver.SourceKindLocal, Pkg: api.NewPackage(), Source: buildscript.NewSource("//", filepath.Join(project, "build.go"), otherDir, api.SourceLocal)}
	if err := CheckoutManifestLocals(makeCtx(map[string]*resolver.PackageNode{"//": mismatchNode}, nil), &InstallManifest{Packages: []InstallManifestEntry{localEntry}}); err == nil || !strings.Contains(err.Error(), "does not match local package") {
		t.Fatalf("mismatched source = %v", err)
	}
	okNode := &resolver.PackageNode{ID: "//", Kind: resolver.SourceKindLocal, Pkg: api.NewPackage(), Source: buildscript.NewSource("//", filepath.Join(project, "build.go"), project, api.SourceLocal)}
	if err := CheckoutManifestLocals(makeCtx(map[string]*resolver.PackageNode{"//": okNode}, nil), &InstallManifest{Packages: []InstallManifestEntry{localEntry}}); err != nil {
		t.Fatalf("successful local checkout: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(project, "file.txt")); err != nil || string(data) != "v1" {
		t.Fatalf("checkout did not restore file: %q, %v", data, err)
	}
	badPathEntry := localEntry
	badPathEntry.Path = "../escape"
	if err := CheckoutManifestLocals(makeCtx(map[string]*resolver.PackageNode{"//": okNode}, nil), &InstallManifest{Packages: []InstallManifestEntry{badPathEntry}}); err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("escaping checkout path = %v", err)
	}
}

func TestCheckoutManifestCommandsAndRemoteEntries(t *testing.T) {
	project := initGitRepo(t, map[string]string{"build.go": "package main\n", "file.txt": "v1"})
	head, err := repo.GetCurrentCommit(project)
	if err != nil {
		t.Fatal(err)
	}
	modDir := filepath.Join(project, "mod")
	if err := os.MkdirAll(modDir, 0755); err != nil {
		t.Fatal(err)
	}
	empty := &InstallManifest{}
	if err := CheckoutManifest(project, "", nil, nil, empty, "missing"); err == nil || !strings.Contains(err.Error(), "not found in manifest") {
		t.Fatalf("filter not found = %v", err)
	}
	skipOnly := &InstallManifest{Packages: []InstallManifestEntry{
		{Name: "//linked", Linked: true, LinkPath: "/x"},
		{Name: "path/mod", Source: "native", Version: resolver.LocalPathVersion, Path: "mod", Ref: "local-path"},
		{Name: "weird/pkg", Source: "unknown"},
		{Name: "official/noref", Source: "registry", URL: "x"},
	}}
	if err := CheckoutManifest(project, "", nil, nil, skipOnly, ""); err != nil {
		t.Fatalf("skip-only CheckoutManifest = %v", err)
	}
	badModule := &InstallManifest{Packages: []InstallManifestEntry{{Name: "path/bad", Source: "native", Version: resolver.LocalPathVersion, Path: "missing", Ref: "local-path"}}}
	if err := CheckoutManifest(project, "", nil, nil, badModule, ""); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("bad path module CheckoutManifest = %v", err)
	}
	remote := InstallManifestEntry{Name: "official/pkg", Source: "registry", URL: "https://example.invalid/repo.git", Ref: "v1.0.0"}
	if err := CheckoutManifestRemoteEntry(project, "", nil, nil, remote); err == nil || !strings.Contains(err.Error(), "source manager unavailable") {
		t.Fatalf("remote without store = %v", err)
	}
	if err := CheckoutManifestRemoteEntry(project, "", nil, nil, InstallManifestEntry{Name: "bad"}); err != nil {
		t.Fatalf("remote no ref = %v", err)
	}
	store := repo.NewSourceStore(filepath.Join(project, ".vmake_deps"), filepath.Join(project, "cache"))
	badName := remote
	badName.Name = "invalid"
	if err := CheckoutManifestRemoteEntry(project, "", store, nil, badName); err == nil || !strings.Contains(err.Error(), "invalid package reference") {
		t.Fatalf("invalid remote ref = %v", err)
	}
	failingRemote := &InstallManifest{Packages: []InstallManifestEntry{{Name: "official/pkg", Source: "registry", URL: "https://example.invalid/repo.git", Ref: "v1.0.0"}}}
	if err := CheckoutManifest(project, "", nil, nil, failingRemote, ""); err == nil {
		t.Fatal("CheckoutManifest with missing store succeeded")
	}

	localDir := filepath.Join(project, "pkg")
	if err := os.MkdirAll(localDir, 0755); err != nil {
		t.Fatal(err)
	}
	entry := InstallManifestEntry{Name: "//pkg", Source: "local", Path: "pkg", Ref: head}
	if err := CheckoutManifestLocalEntry(project, nil, InstallManifestEntry{Name: "x", Linked: true}); err != nil {
		t.Fatalf("local linked skip = %v", err)
	}
	if err := CheckoutManifestLocalEntry(project, nil, InstallManifestEntry{Name: "x", Source: "native", Version: resolver.LocalPathVersion, Path: "mod"}); err != nil {
		t.Fatalf("local path module skip = %v", err)
	}
	if err := CheckoutManifestLocalEntry(project, nil, InstallManifestEntry{Name: "x", Path: "missing", Ref: "unknown"}); err != nil {
		t.Fatalf("local unknown ref skip = %v", err)
	}
	if err := CheckoutManifestLocalEntry(project, nil, InstallManifestEntry{Name: "x", Path: "missing", Ref: head}); err != nil {
		t.Fatalf("local missing path skip = %v", err)
	}
	if err := CheckoutManifestLocalEntry(project, nil, InstallManifestEntry{Name: "x", Path: filepath.Join("..", "escape"), Ref: head}); err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("local escape = %v", err)
	}
	if err := CheckoutManifestLocalEntry(project, nil, entry); err == nil || !strings.Contains(err.Error(), "build.go not found") {
		t.Fatalf("local no build.go = %v", err)
	}
	writeFile := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(filepath.Join(localDir, "build.go"), "package main\n")
	testGit(t, project, "add", "pkg/build.go")
	testGit(t, project, "commit", "-qm", "pkg")
	headPkg, err := repo.GetCurrentCommit(project)
	if err != nil {
		t.Fatal(err)
	}
	entry.Ref = headPkg
	if err := CheckoutManifestLocalEntry(project, nil, entry); err != nil {
		t.Fatalf("local checkout = %v", err)
	}

	writeFile(filepath.Join(localDir, "build.go"), "package main\nfunc Broken( {\n")
	if err := CheckoutManifestLocalEntry(project, nil, entry); err == nil || !strings.Contains(err.Error(), "load build.go") {
		t.Fatalf("invalid script checkout = %v", err)
	}
	urlRepo := initGitRepo(t, map[string]string{"payload.txt": "x"})
	writeFile(filepath.Join(localDir, "build.go"), "package main\nimport \"github.com/spock2300/vmake/pkg/api\"\nfunc Main(p *api.Package){ p.SetGit(\""+urlRepo+"\") }\n")
	urlHead, err := repo.GetCurrentCommit(urlRepo)
	if err != nil {
		t.Fatal(err)
	}
	entry.Ref = urlHead
	if err := CheckoutManifestLocalEntry(project, nil, entry); err != nil {
		t.Fatalf("managed local checkout without manager = %v", err)
	}
	mgr := repo.NewSourceManager(filepath.Join(project, ".vmake_deps"), filepath.Join(project, "cache"))
	if err := CheckoutManifestLocalEntry(project, mgr, entry); err != nil {
		t.Fatalf("managed local checkout with manager = %v", err)
	}
}

func TestCheckoutRemoteMaterializeAndProvenance(t *testing.T) {
	urlRepo := initGitRepo(t, map[string]string{"file.txt": "v1"})
	testGit(t, urlRepo, "tag", "v1.0.0")
	project := canonicalTempDir(t)
	store := repo.NewSourceStore(filepath.Join(project, ".vmake_deps"), filepath.Join(project, "cache"))
	entry := InstallManifestEntry{Name: "official/pkg", Source: "registry", URL: urlRepo, Ref: "v1.0.0"}
	if err := CheckoutManifestRemoteEntry(project, "", store, nil, entry); err != nil {
		t.Fatal(err)
	}
	entry.Source = "git"
	entry.Name = "official/member"
	if err := CheckoutManifestRemoteEntry(project, "", store, func(repoName, pkgName string) *api.Package {
		if repoName != "official" || pkgName != "member" {
			t.Errorf("newPkgRef = %s/%s", repoName, pkgName)
		}
		return api.NewPackage()
	}, entry); err != nil {
		t.Fatal(err)
	}

	root := linkTestGitRepo(t, map[string]string{"build.go": "package main\n"})
	testGit(t, root, "tag", "v1")
	managed := filepath.Join(root, "managed")
	if err := os.MkdirAll(managed, 0755); err != nil {
		t.Fatal(err)
	}
	prov, err := resolveGitProvenance(context.Background(), root, root, false, map[string]gitProvenance{})
	if err != nil || prov.ref == "" || prov.version != "v1" {
		t.Fatalf("resolveGitProvenance = %+v, %v", prov, err)
	}
	cache := map[string]gitProvenance{}
	if _, err := resolveGitProvenance(context.Background(), root, root, false, cache); err != nil || len(cache) != 1 {
		t.Fatalf("provenance cache = %v, %v", cache, err)
	}
	outside := canonicalTempDir(t)
	if prov, err := resolveGitProvenance(context.Background(), managed, outside, true, map[string]gitProvenance{}); err != nil || prov.version != "unknown" {
		t.Fatalf("managed outside root = %+v, %v", prov, err)
	}
	if prov, err := resolveGitProvenance(context.Background(), outside, root, true, map[string]gitProvenance{}); err != nil || prov.version != "unknown" {
		t.Fatalf("managed outside project = %+v, %v", prov, err)
	}
}
