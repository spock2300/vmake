package build

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

// installInfoFor builds the PkgInstallInfo a build session produces: one
// placement per target, computed by PlacementFor rather than re-derived.
func installInfoFor(t *testing.T, pkgName string, graph *BuildGraph, dirs *api.PkgDirs, buildKey, targetOS string) *PkgInstallInfo {
	t.Helper()
	pkgInfo := &PkgInfo{PkgDirs: *dirs, BuildKey: buildKey}
	info := &PkgInstallInfo{
		BuildDir:   dirs.BuildDir,
		TargetOS:   targetOS,
		Placements: make(map[string]ArtifactPlacement),
	}
	for _, node := range graph.Nodes {
		if node.PkgName != pkgName || node.Target == nil {
			continue
		}
		placement, err := PlacementFor(node.Target, pkgInfo, targetOS)
		if err != nil {
			t.Fatalf("PlacementFor %s: %v", node.Target.Name(), err)
		}
		info.Placements[node.Target.Name()] = placement
	}
	return info
}

func TestInstallRejectsInvalidDestinationsWithoutDeclarations(t *testing.T) {
	for _, tc := range []struct {
		name, dest string
		kind       api.TargetKind
	}{
		{"extra", "../../outside/extra", api.TargetBinary},
		{"normalized-root", "share/..", api.TargetBinary},
		{"directory", "../outside/dir", api.TargetBinary},
		{"regular", "../../outside", api.TargetBinary},
		{"void", "../../outside", api.TargetVoid},
		{"name", "../../../outside/app", api.TargetBinary},
		{"unclean", "a/../b", api.TargetBinary},
		{"abs", "/not-relative", api.TargetBinary},
		{"volume", "D:/lib", api.TargetBinary},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dirs := &api.PkgDirs{SourceDir: root, BuildDir: filepath.Join(root, "build")}
			prefix := filepath.Join(root, "out", "prefix")
			writeTestFiles(t, root, map[string]string{"build/app": "output", "data/file": "extra"})
			target := api.NewTargetRegistry().Target("app").SetKind(tc.kind).SetInstall(true)
			if tc.kind == api.TargetVoid {
				target.AddOutputs("build/app")
			}
			graph, err := NewBuildGraph(map[string]map[string]*api.Target{"p": {"app": target}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			info := installInfoFor(t, "p", graph, dirs, "k", "linux")
			placement := info.Placements["app"]
			switch tc.name {
			case "extra", "normalized-root":
				info.InstallItems = []api.InstallItem{{Src: "data/file", Dest: tc.dest}}
			case "directory":
				info.InstallItems = []api.InstallItem{{Src: "data", Dest: tc.dest}}
			case "name":
				placement.InstallName = tc.dest
			default:
				placement.InstallSubdir = tc.dest
			}
			info.Placements["app"] = placement
			installer := NewArtifactInstaller(graph, map[string]*api.PkgDirs{"p": dirs}, prefix)
			installer.SetPackageInfo("p", info)
			if err := installer.InstallAll(nil); err == nil {
				t.Error("accepted invalid destination", tc.dest)
			}
			for _, outside := range []string{"outside", "out/outside"} {
				if _, err := os.Lstat(filepath.Join(root, outside)); !os.IsNotExist(err) {
					t.Errorf("created %s outside the prefix: %v", outside, err)
				}
			}
			if got := installer.InstalledFiles(); len(got) != 0 {
				t.Errorf("recorded failed installation: %+v", got)
			}
		})
	}
}

func TestInstallRejectsSymlinkDestinations(t *testing.T) {
	for _, link := range []string{
		"bin", "bin/app", "bin/post.bin", "bin/import.a", "include", "include/file.h",
		"include/sub", "include/sub/api.h", "share", "share/sub", "share/sub/file", "single",
	} {
		t.Run(link, func(t *testing.T) {
			root := t.TempDir()
			dirs := &api.PkgDirs{SourceDir: root, BuildDir: filepath.Join(root, "build")}
			prefix := filepath.Join(root, "prefix")
			outside := filepath.Join(root, "outside")
			writeTestFiles(t, root, map[string]string{
				"build/app": "binary", "build/import.a": "import", "build/post.bin": "post",
				"headers/sub/api.h": "api", "file.h": "include", "data/sub/file": "data", "outside/keep": "old",
			})
			dest := filepath.Join(prefix, link)
			if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
				t.Fatal(err)
			}
			pointTo := outside
			if strings.Contains(link, ".") || link == "bin/app" || link == "share/sub/file" || link == "single" {
				pointTo = filepath.Join(outside, "keep")
			}
			if err := os.Symlink(pointTo, dest); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			target := api.NewTargetRegistry().Target("app").AddPublicIncludes("headers", "file.h")
			graph, err := NewBuildGraph(map[string]map[string]*api.Target{"p": {"app": target}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			info := installInfoFor(t, "p", graph, dirs, "k", "linux")
			placement := info.Placements["app"]
			placement.ImportLib = filepath.Join(root, "build", "import.a")
			placement.PostLinkOutputs = []string{filepath.Join(root, "build", "post.bin")}
			info.Placements["app"] = placement
			info.InstallItems = []api.InstallItem{{Src: "data", Dest: "share"}, {Src: "file.h", Dest: "single"}}
			installer := NewArtifactInstaller(graph, map[string]*api.PkgDirs{"p": dirs}, prefix)
			installer.SetInstallType("sdk")
			installer.SetPackageInfo("p", info)
			if err := installer.InstallAll(nil); err == nil || !strings.Contains(err.Error(), "symlink") {
				t.Errorf("expected symlink error for %s, got %v", link, err)
			}
			if got, err := os.ReadDir(outside); err != nil || len(got) != 1 {
				t.Errorf("unexpected outside files %v: %v", got, err)
			}
			if data, err := os.ReadFile(filepath.Join(outside, "keep")); err != nil || string(data) != "old" {
				t.Errorf("overwrote outside target: %q, %v", data, err)
			}
		})
	}
}

func TestInstallPrefixRootAndAbsoluteSources(t *testing.T) {
	for _, dest := range []string{"", ".", "./."} {
		t.Run(dest, func(t *testing.T) {
			source, other, prefix := t.TempDir(), t.TempDir(), t.TempDir()
			writeTestFiles(t, other, map[string]string{"asset": "a", "tree/nested/file": "b"})
			target := api.NewTargetRegistry().Target("pack").SetKind(api.TargetVoid)
			graph, err := NewBuildGraph(map[string]map[string]*api.Target{"p": {"pack": target}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			dirs := &api.PkgDirs{SourceDir: source}
			info := installInfoFor(t, "p", graph, dirs, "k", "linux")
			info.InstallItems = []api.InstallItem{
				{Src: filepath.Join(other, "asset"), Dest: dest},
				{Src: filepath.Join(other, "tree"), Dest: dest},
				{Src: "missing", Dest: "missing"},
			}
			installer := NewArtifactInstaller(graph, map[string]*api.PkgDirs{"p": dirs}, prefix)
			installer.SetPackageInfo("p", info)
			if err := installer.InstallAll(nil); err != nil {
				t.Fatal(err)
			}
			for name, want := range map[string]string{"asset": "a", "nested/file": "b"} {
				if data, err := os.ReadFile(filepath.Join(prefix, name)); err != nil || string(data) != want {
					t.Errorf("root install %s: %q, %v", name, data, err)
				}
			}
			if files := installer.InstalledFiles(); len(files) != 2 {
				t.Errorf("installed files: %+v", files)
			}
		})
	}
}

func TestArtifactInstallerConsumesPlacement(t *testing.T) {
	source := t.TempDir()
	placement := ArtifactPlacement{
		OutputPath:    "out/custom-app",
		ImportLib:     filepath.Join(source, "out", "custom-app.a"),
		InstallSubdir: "bin",
		InstallName:   "renamed",
	}
	installer := NewArtifactInstaller(&BuildGraph{}, map[string]*api.PkgDirs{
		"p": {SourceDir: source, BuildDir: filepath.Join(source, "build")},
	}, t.TempDir())

	if got, want := installer.getOutputPath("p", placement), filepath.Join(source, "out", "custom-app"); got != want {
		t.Fatalf("output path = %q, want %q", got, want)
	}
	if got, want := placement.InstallPath("prefix"), filepath.Join("prefix", "bin", "renamed"); got != want {
		t.Fatalf("install path = %q, want %q", got, want)
	}
}

// A target without a placement was not produced by this build, so it must not
// be installed even when a file with the derived name happens to exist.
func TestArtifactInstallerSkipsTargetsWithoutPlacement(t *testing.T) {
	source := t.TempDir()
	buildDir := filepath.Join(source, "build")
	if err := os.MkdirAll(buildDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(buildDir, "app"), []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	target := api.NewTargetRegistry().Target("app").SetKind(api.TargetBinary).SetDefault(true)
	targets := map[string]map[string]*api.Target{"p": {"app": target}}
	graph, err := NewBuildGraph(targets, nil)
	if err != nil {
		t.Fatal(err)
	}
	prefix := filepath.Join(source, "install")
	installer := NewArtifactInstaller(graph, map[string]*api.PkgDirs{
		"p": {SourceDir: source, BuildDir: buildDir},
	}, prefix)
	installer.SetPackageInfo("p", &PkgInstallInfo{BuildDir: buildDir, TargetOS: "linux"})
	if err := installer.InstallAll(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(prefix, "bin", "app")); !os.IsNotExist(err) {
		t.Fatalf("target without a placement was installed: %v", err)
	}
}

// A void target is an action, not an artifact: even a same-named file in the
// build directory must not be installed.
func TestArtifactInstallerSkipsVoidTargets(t *testing.T) {
	source := t.TempDir()
	buildDir := filepath.Join(source, "build")
	if err := os.MkdirAll(buildDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(buildDir, "gen"), []byte("codegen"), 0o644); err != nil {
		t.Fatal(err)
	}
	target := api.NewTargetRegistry().Target("gen").SetKind(api.TargetVoid).SetDefault(true)
	targets := map[string]map[string]*api.Target{"p": {"gen": target}}
	graph, err := NewBuildGraph(targets, nil)
	if err != nil {
		t.Fatal(err)
	}
	dirs := &api.PkgDirs{SourceDir: source, BuildDir: buildDir}
	prefix := filepath.Join(source, "install")
	installer := NewArtifactInstaller(graph, map[string]*api.PkgDirs{"p": dirs}, prefix)
	// Even a placement that looks installable must be ignored for a void target:
	// the kind check, not the placement, is what protects generated files.
	installer.SetPackageInfo("p", &PkgInstallInfo{
		BuildDir: buildDir,
		TargetOS: "linux",
		Placements: map[string]ArtifactPlacement{
			"gen": {OutputPath: filepath.Join(buildDir, "gen"), InstallSubdir: "bin", InstallName: "gen"},
		},
	})
	if err := installer.InstallAll(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(prefix, "gen")); !os.IsNotExist(err) {
		t.Fatalf("void target output was installed: %v", err)
	}
}

func TestArtifactInstallerInstallsVoidTargetWhenExplicitlyEnabled(t *testing.T) {
	source := t.TempDir()
	buildDir := filepath.Join(source, "build")
	outDir := filepath.Join(buildDir, "out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	imgPath := filepath.Join(outDir, "fw.img")
	sigPath := filepath.Join(outDir, "fw.sig")
	if err := os.WriteFile(imgPath, []byte("image-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sigPath, []byte("sig-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	rootVoid := api.NewTargetRegistry().Target("pack_root").
		SetKind(api.TargetVoid).
		SetDefault(true).
		AddOutputs(api.BindBuildDirToken()+"/out/fw.img", api.BindBuildDirToken()+"/out/fw.sig").
		SetInstall(true)
	subVoid := api.NewTargetRegistry().Target("pack_sub").
		SetKind(api.TargetVoid).
		SetDefault(true).
		AddOutputs(api.BindBuildDirToken() + "/out/fw.img").
		SetInstallDir("firmware").
		SetInstall(true)
	defaultVoid := api.NewTargetRegistry().Target("pack_default").
		SetKind(api.TargetVoid).
		SetDefault(true).
		AddOutputs(api.BindBuildDirToken() + "/out/fw.sig")

	targets := map[string]map[string]*api.Target{
		"p": {
			"pack_root":    rootVoid,
			"pack_sub":     subVoid,
			"pack_default": defaultVoid,
		},
	}
	graph, err := NewBuildGraph(targets, nil)
	if err != nil {
		t.Fatal(err)
	}
	dirs := &api.PkgDirs{SourceDir: source, BuildDir: buildDir}
	prefix := filepath.Join(source, "install")
	installer := NewArtifactInstaller(graph, map[string]*api.PkgDirs{"p": dirs}, prefix)
	installer.SetPackageInfo("p", installInfoFor(t, "p", graph, dirs, "k", "linux"))

	if err := installer.InstallAll(nil); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		filepath.Join(prefix, "fw.img"),
		filepath.Join(prefix, "fw.sig"),
		filepath.Join(prefix, "firmware", "fw.img"),
	} {
		if _, err := os.Stat(want); err != nil {
			t.Fatalf("expected installed file %s: %v", want, err)
		}
	}
	installed := installer.InstalledFiles()
	if len(installed) != 3 {
		t.Fatalf("installed files count = %d, want 3: %+v", len(installed), installed)
	}
}
