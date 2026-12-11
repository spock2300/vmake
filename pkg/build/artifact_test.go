package build

import (
	"path/filepath"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func TestArtifactPlacementForSharedTarget(t *testing.T) {
	target := api.NewTargetRegistry().Target("app").SetKind(api.TargetShared).SetInstallDir("custom")
	pkg := api.NewPackage().SetName("app")
	info := &PkgInfo{PkgDirs: api.PkgDirs{SourceDir: "/src", BuildDir: "/build", InstallDir: "/stage"}}
	s := &Scheduler{packages: map[string]PackageSpec{"app": {Pkg: pkg, Platform: api.Platform{OS: "windows"}, Info: info}}}
	resolved := &ResolvedTarget{Node: &BuildNode{PkgName: "app", FullName: "app:app", Target: target}, OutputPath: "/build/app.dll"}
	placement, err := s.placementFor(resolved, info)
	if err != nil {
		t.Fatalf("placementFor: %v", err)
	}
	if want := "/build/libapp.dll"; placement.OutputPath != want {
		t.Fatalf("output = %q, want %q", placement.OutputPath, want)
	}
	if placement.StageLibDir != filepath.Join("/stage", "lib") || placement.StageIncludeDir != filepath.Join("/stage", "include") {
		t.Fatalf("stage dirs = %q %q", placement.StageLibDir, placement.StageIncludeDir)
	}
	if placement.InstallSubdir != "custom" || placement.InstallName != "libapp.dll" {
		t.Fatalf("install = %q/%q", placement.InstallSubdir, placement.InstallName)
	}
	if want := "/build/libapp.dll.a"; placement.ImportLib != want {
		t.Fatalf("import lib = %q, want %q", placement.ImportLib, want)
	}
	if placement.Kind != api.TargetShared || placement.IsTest {
		t.Fatalf("placement = %+v", placement)
	}
}

func TestArtifactPlacementForObjectUsesKindDir(t *testing.T) {
	target := api.NewTargetRegistry().Target("obj").SetKind(api.TargetObject)
	pkg := api.NewPackage().SetName("app")
	info := &PkgInfo{PkgDirs: api.PkgDirs{SourceDir: "/src", BuildDir: "/build", InstallDir: "/stage"}}
	s := &Scheduler{packages: map[string]PackageSpec{"app": {Pkg: pkg, Platform: api.Platform{OS: "linux"}, Info: info}}}
	resolved := &ResolvedTarget{Node: &BuildNode{PkgName: "app", FullName: "app:obj", Target: target}, OutputPath: "/build/obj.o"}
	placement, err := s.placementFor(resolved, info)
	if err != nil {
		t.Fatalf("placementFor: %v", err)
	}
	if placement.ImportLib != "" {
		t.Fatalf("object import lib = %q", placement.ImportLib)
	}
	if placement.InstallName != "obj.o" {
		t.Fatalf("install name = %q", placement.InstallName)
	}
}

func TestArtifactPlacementPrebuiltSharedHasNoImportLibrary(t *testing.T) {
	info := &PkgInfo{PkgDirs: api.PkgDirs{SourceDir: "/src", BuildDir: "/build"}}

	built, err := PlacementFor(api.NewTargetRegistry().Target("app").SetKind(api.TargetShared), info, "windows")
	if err != nil {
		t.Fatalf("PlacementFor: %v", err)
	}
	if want := "/build/libapp.dll.a"; built.ImportLib != want {
		t.Fatalf("built import lib = %q, want %q", built.ImportLib, want)
	}

	prebuilt, err := PlacementFor(api.NewTargetRegistry().Target("app").SetKind(api.TargetShared).SetPrebuilt("shipped/libapp.dll"), info, "windows")
	if err != nil {
		t.Fatalf("PlacementFor(prebuilt): %v", err)
	}
	if prebuilt.ImportLib != "" {
		t.Fatalf("prebuilt import lib = %q, want none", prebuilt.ImportLib)
	}
	if prebuilt.OutputPath != built.OutputPath {
		t.Fatalf("prebuilt output = %q, want %q", prebuilt.OutputPath, built.OutputPath)
	}
}

func TestArtifactPlacementRequiresAnAbsoluteBuildDirectory(t *testing.T) {
	target := api.NewTargetRegistry().Target("app").SetKind(api.TargetStatic)
	if _, err := PlacementFor(target, &PkgInfo{PkgDirs: api.PkgDirs{SourceDir: "/src", BuildDir: "build"}}, "linux"); err == nil {
		t.Fatal("PlacementFor with a relative build dir = nil error, want a diagnostic")
	}
	placement, err := PlacementFor(target, &PkgInfo{PkgDirs: api.PkgDirs{SourceDir: "/src", BuildDir: "/abs/build"}}, "linux")
	if err != nil {
		t.Fatalf("PlacementFor: %v", err)
	}
	if placement.OutputPath != "/abs/build/libapp.a" {
		t.Fatalf("OutputPath = %q, want /abs/build/libapp.a", placement.OutputPath)
	}
	if placement.ImportLibPath() != "" {
		t.Fatalf("static placement = %+v, want no import lib", placement)
	}
}

func TestArtifactPlacementWithoutBuildDirReportsTheLayoutPlaceholder(t *testing.T) {
	placement, err := PlacementFor(api.NewTargetRegistry().Target("app").SetKind(api.TargetStatic),
		&PkgInfo{PkgDirs: api.PkgDirs{SourceDir: "/src"}, BuildKey: "k"}, "linux")
	if err != nil {
		t.Fatalf("PlacementFor: %v", err)
	}
	if placement.OutputPath != BuildPath(".", "k", "libapp.a") {
		t.Fatalf("OutputPath = %q, want the layout placeholder", placement.OutputPath)
	}
}

func TestArtifactPlacementStagedPathsDeriveFromInstallName(t *testing.T) {
	info := &PkgInfo{PkgDirs: api.PkgDirs{SourceDir: "/src", BuildDir: "/build", InstallDir: "/stage"}}
	placement, err := PlacementFor(api.NewTargetRegistry().Target("app").SetKind(api.TargetShared), info, "windows")
	if err != nil {
		t.Fatalf("PlacementFor: %v", err)
	}
	if want := filepath.Join("/stage", "lib", "libapp.dll"); placement.StagedLibPath() != want {
		t.Fatalf("StagedLibPath = %q, want %q", placement.StagedLibPath(), want)
	}
	if want := filepath.Join("/stage", "lib", "libapp.dll.a"); placement.StagedImportLibPath() != want {
		t.Fatalf("StagedImportLibPath = %q, want %q", placement.StagedImportLibPath(), want)
	}
	if want := filepath.Join("/stage", "include"); placement.StagedIncludeDir() != want {
		t.Fatalf("StagedIncludeDir = %q, want %q", placement.StagedIncludeDir(), want)
	}
	if want := filepath.Join("/prefix", "lib", "libapp.dll"); placement.InstallPath("/prefix") != want {
		t.Fatalf("InstallPath = %q, want %q", placement.InstallPath("/prefix"), want)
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
