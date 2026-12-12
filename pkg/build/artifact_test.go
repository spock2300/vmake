package build

import (
	"path/filepath"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func placementTestInfo(t *testing.T) *PkgInfo {
	t.Helper()
	root := t.TempDir()
	return NewPkgInfo(api.PkgDirs{SourceDir: root, BuildDir: filepath.Join(root, "build"), InstallDir: filepath.Join(root, "stage")}, "")
}

func TestArtifactPlacementForSharedTarget(t *testing.T) {
	target := api.NewTargetRegistry().Target("app").SetKind(api.TargetShared).SetInstallDir("custom")
	info := placementTestInfo(t)
	s := &Scheduler{packages: map[string]PackageSpec{"app": {Platform: api.Platform{OS: "windows"}, Info: info}}}
	placement, err := s.placementFor(&BuildNode{PkgName: "app", Target: target}, info)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(info.BuildDir, "libapp.dll"); placement.OutputPath != want {
		t.Fatalf("output = %q, want %q", placement.OutputPath, want)
	}
	if placement.StageLibDir != filepath.Join(info.InstallDir, "lib") || placement.StageIncludeDir != filepath.Join(info.InstallDir, "include") {
		t.Fatalf("stage dirs = %q %q", placement.StageLibDir, placement.StageIncludeDir)
	}
	if placement.InstallSubdir != "custom" || placement.InstallName != "libapp.dll" {
		t.Fatalf("install = %q/%q", placement.InstallSubdir, placement.InstallName)
	}
	if want := filepath.Join(info.BuildDir, "libapp.dll.a"); placement.ImportLib != want {
		t.Fatalf("import lib = %q, want %q", placement.ImportLib, want)
	}
	if placement.Kind != api.TargetShared || placement.IsTest {
		t.Fatalf("placement = %+v", placement)
	}
}

func TestArtifactPlacementForObjectUsesKindDir(t *testing.T) {
	target := api.NewTargetRegistry().Target("obj").SetKind(api.TargetObject)
	p, err := PlacementFor(target, placementTestInfo(t), "linux")
	if err != nil {
		t.Fatal(err)
	}
	if p.ImportLib != "" || p.InstallName != "obj.o" || p.InstallSubdir != api.TargetObject.InstallDir() {
		t.Fatalf("object placement = %+v", p)
	}
}

func TestArtifactPlacementPrebuiltSharedHasNoImportLibrary(t *testing.T) {
	info := placementTestInfo(t)
	target := api.NewTargetRegistry().Target("app").SetKind(api.TargetShared)
	built, err := PlacementFor(target, info, "windows")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(info.BuildDir, "libapp.dll.a"); built.ImportLib != want {
		t.Fatalf("built import lib = %q, want %q", built.ImportLib, want)
	}
	prebuilt, err := PlacementFor(target.SetPrebuilt("shipped/libapp.dll"), info, "windows")
	if err != nil {
		t.Fatal(err)
	}
	if prebuilt.ImportLib != "" || prebuilt.OutputPath != built.OutputPath {
		t.Fatalf("prebuilt placement = %+v, want %q with no import library", prebuilt, built.OutputPath)
	}
}

func TestArtifactPlacementRequiresAnAbsoluteBuildDirectory(t *testing.T) {
	target := api.NewTargetRegistry().Target("app").SetKind(api.TargetStatic)
	info := placementTestInfo(t)
	placement, err := PlacementFor(target, info, "linux")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(info.BuildDir, "libapp.a"); placement.OutputPath != want || placement.ImportLibPath() != "" {
		t.Fatalf("static placement = %+v, want %q with no import library", placement, want)
	}
	info.BuildDir = "build"
	if _, err := PlacementFor(target, info, "linux"); err == nil {
		t.Fatal("relative build directory accepted")
	}
}

func TestArtifactPlacementWithoutBuildDirReportsTheLayoutPlaceholder(t *testing.T) {
	placement, err := PlacementFor(api.NewTargetRegistry().Target("app").SetKind(api.TargetStatic), NewPkgInfo(api.PkgDirs{SourceDir: t.TempDir()}, "k"), "linux")
	if err != nil {
		t.Fatal(err)
	}
	if placement.OutputPath != BuildPath(".", "k", "libapp.a") {
		t.Fatalf("OutputPath = %q, want the layout placeholder", placement.OutputPath)
	}
}

func TestArtifactPlacementStagedPathsDeriveFromInstallName(t *testing.T) {
	info := placementTestInfo(t)
	placement, err := PlacementFor(api.NewTargetRegistry().Target("app").SetKind(api.TargetShared), info, "windows")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(info.InstallDir, "lib", "libapp.dll"); placement.StagedLibPath() != want {
		t.Fatalf("StagedLibPath = %q, want %q", placement.StagedLibPath(), want)
	}
	if want := filepath.Join(info.InstallDir, "lib", "libapp.dll.a"); placement.StagedImportLibPath() != want {
		t.Fatalf("StagedImportLibPath = %q, want %q", placement.StagedImportLibPath(), want)
	}
	if want := filepath.Join(info.InstallDir, "include"); placement.StagedIncludeDir() != want {
		t.Fatalf("StagedIncludeDir = %q, want %q", placement.StagedIncludeDir(), want)
	}
	prefix := t.TempDir()
	if want := filepath.Join(prefix, "lib", "libapp.dll"); placement.InstallPath(prefix) != want {
		t.Fatalf("InstallPath = %q, want %q", placement.InstallPath(prefix), want)
	}
}

func placementOutput(t *testing.T, target *api.Target, info *PkgInfo, targetOS string) string {
	t.Helper()
	placement, err := PlacementFor(target, info, targetOS)
	if err != nil {
		t.Fatalf("PlacementFor: %v", err)
	}
	return placement.OutputPath
}
