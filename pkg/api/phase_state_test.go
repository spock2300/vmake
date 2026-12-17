package api

import (
	"path/filepath"
	"testing"

	"github.com/spock2300/vmake/pkg/toolchain"
)

func testBuildFacts(pkg *Package, name, srcDir, buildDir string) BindPhaseFacts {
	return BindPhaseFacts{
		Phase:     BindPhaseBuild,
		Name:      name,
		Package:   pkg,
		Dirs:      PkgDirs{SourceDir: srcDir, BuildDir: buildDir, InstallDir: filepath.Join(buildDir, "install")},
		Platform:  Platform{OS: "none"},
		Toolchain: toolchain.GetBuiltinHost(),
	}
}

func TestBindNewPhaseStateRequiresFacts(t *testing.T) {
	pkg := NewPackage().SetName("//app")
	tc := toolchain.GetBuiltinHost()
	full := BindPhaseFacts{
		Name:      "//app",
		Package:   pkg,
		Dirs:      PkgDirs{SourceDir: "/src", BuildDir: "/build", InstallDir: "/install"},
		Platform:  Platform{OS: "none"},
		Toolchain: tc,
	}

	tests := []struct {
		name  string
		phase BindPhase
		drop  func(*BindPhaseFacts)
		fact  string
	}{
		{"build/phase", BindPhaseBuild, func(f *BindPhaseFacts) { f.Phase = 0 }, "Phase"},
		{"unknown phase", BindPhase(255), func(*BindPhaseFacts) {}, "Phase"},
		{"build/name", BindPhaseBuild, func(f *BindPhaseFacts) { f.Name = "" }, "Name"},
		{"build/package", BindPhaseBuild, func(f *BindPhaseFacts) { f.Package = nil }, "Package"},
		{"build/source", BindPhaseBuild, func(f *BindPhaseFacts) { f.Dirs.SourceDir = "" }, "Dirs.SourceDir"},
		{"install/build", BindPhaseInstall, func(f *BindPhaseFacts) { f.Dirs.BuildDir = "" }, "Dirs.BuildDir"},
		{"build/platform", BindPhaseBuild, func(f *BindPhaseFacts) { f.Platform = Platform{} }, "Platform.OS"},
		{"install/source", BindPhaseInstall, func(f *BindPhaseFacts) { f.Dirs.SourceDir = "" }, "Dirs.SourceDir"},
		{"install/toolchain", BindPhaseInstall, func(f *BindPhaseFacts) { f.Toolchain = nil }, "Toolchain"},
		{"clean/source", BindPhaseClean, func(f *BindPhaseFacts) { f.Dirs.SourceDir = "" }, "Dirs.SourceDir"},
		{"clean/build", BindPhaseClean, func(f *BindPhaseFacts) { f.Dirs.BuildDir = "" }, "Dirs.BuildDir"},
		{"clean/platform", BindPhaseClean, func(f *BindPhaseFacts) { f.Platform = Platform{} }, "Platform.OS"},
		{"deps/package", BindPhaseConfigureDeps, func(f *BindPhaseFacts) { f.Package = nil }, "Package"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			facts := full
			facts.Phase = tt.phase
			tt.drop(&facts)
			if _, err := BindNewPhaseState(facts); err == nil {
				t.Fatalf("BindNewPhaseState(%s) = nil error, want BindPhaseError(%s)", tt.name, tt.fact)
			} else if phaseErr, ok := err.(*BindPhaseError); !ok {
				t.Fatalf("error = %T (%v), want *BindPhaseError", err, err)
			} else if phaseErr.Fact != tt.fact {
				t.Fatalf("BindPhaseError.Fact = %q, want %q", phaseErr.Fact, tt.fact)
			}
		})
	}
}

func TestBindNewPhaseStateAllowsIndependentToolchainAndCleanWithoutCompiler(t *testing.T) {
	pkg := NewPackage().SetName("//data")
	if _, err := BindNewPhaseState(BindPhaseFacts{
		Phase:               BindPhaseBuild,
		Name:                "//data",
		Package:             pkg,
		Dirs:                PkgDirs{SourceDir: "/src", BuildDir: "/build", InstallDir: "/install"},
		Platform:            Platform{OS: "none"},
		CompilerIndependent: true,
	}); err != nil {
		t.Fatalf("compiler-independent build state: %v", err)
	}
	if _, err := BindNewPhaseState(BindPhaseFacts{
		Phase:    BindPhaseClean,
		Name:     "//data",
		Package:  pkg,
		Dirs:     PkgDirs{SourceDir: "/src", BuildDir: "/build"},
		Platform: Platform{OS: "none"},
	}); err != nil {
		t.Fatalf("clean state without toolchain: %v", err)
	}
}

func TestBindNewPhaseStateDefaultsBudgetAndGlobals(t *testing.T) {
	state, err := BindNewPhaseState(testBuildFacts(NewPackage().SetName("//app"), "//app", "/src", "/build"))
	if err != nil {
		t.Fatalf("BindNewPhaseState: %v", err)
	}
	if state.buildRuntime != nil {
		t.Fatalf("buildRuntime = %+v, want nil for an absent budget", state.buildRuntime)
	}
	if state.globalCFlags != nil || state.globalLinks != nil {
		t.Fatalf("global flags = %v/%v, want nil", state.globalCFlags, state.globalLinks)
	}
}

func TestEmptyCallbacksStillRequireMatchingPhase(t *testing.T) {
	facts := testBuildFacts(NewPackage().SetName("//app"), "//app", t.TempDir(), t.TempDir())
	if err := BindEvalClean(BindLifecycleInput{Facts: facts}); err == nil {
		t.Error("clean accepted build facts")
	}
	if _, err := BindEvalConfigureDeps(BindConfigureDepsInput{Facts: facts}); err == nil {
		t.Error("configure-deps accepted build facts")
	}
}

func TestBindEvalInstallRejectsBuildPhaseFacts(t *testing.T) {
	pkg := NewPackage().SetName("//app")
	pkg.OnInstall(func(*InstallContext) { t.Error("OnInstall ran with build-phase facts") })
	facts := testBuildFacts(pkg, "//app", t.TempDir(), "")
	facts.Toolchain = nil
	_, err := BindEvalInstall(BindLifecycleInput{Facts: facts})
	if e, ok := err.(*BindPhaseError); !ok || e.Phase != BindPhaseInstall || e.Fact != "Phase" {
		t.Fatalf("wrong-phase error = %#v", err)
	}
}

func TestBindEvalInstallSuppliesPhaseFacts(t *testing.T) {
	pkg := NewPackage().SetName("//app")
	srcDir := t.TempDir()
	tc := toolchain.GetBuiltinHost()
	var gotToolchain *toolchain.Toolchain
	var gotBuildDir, gotTargetOS string
	pkg.OnInstall(func(ctx *InstallContext) {
		gotToolchain = ctx.Toolchain()
		gotBuildDir = ctx.BuildDir()
		gotTargetOS = ctx.TargetOS()
		ctx.AddInstalls("/tmp/out.bin", "bin/out.bin")
	})
	res, err := BindEvalInstall(BindLifecycleInput{
		Facts: BindPhaseFacts{
			Phase:     BindPhaseInstall,
			Name:      "//app",
			Package:   pkg,
			Dirs:      PkgDirs{SourceDir: srcDir, BuildDir: "/build", InstallDir: "/install"},
			Platform:  Platform{OS: "none"},
			Toolchain: tc,
		},
	})
	if err != nil {
		t.Fatalf("BindEvalInstall: %v", err)
	}
	if gotToolchain != tc {
		t.Fatalf("InstallContext.Toolchain() = %v, want %v", gotToolchain, tc)
	}
	if gotBuildDir != "/build" {
		t.Fatalf("InstallContext.BuildDir() = %q, want /build", gotBuildDir)
	}
	if gotTargetOS != "none" {
		t.Fatalf("InstallContext.TargetOS() = %q, want none", gotTargetOS)
	}
	if len(res.Items) != 1 {
		t.Fatalf("install items = %d, want 1", len(res.Items))
	}
}

func TestBindEvalCleanSuppliesPhaseFacts(t *testing.T) {
	pkg := NewPackage().SetName("//app")
	srcDir := t.TempDir()
	var gotBuildDir, gotTargetOS string
	var gotToolchain *toolchain.Toolchain
	pkg.OnClean(func(ctx *CleanContext) {
		gotBuildDir = ctx.BuildDir()
		gotTargetOS = ctx.TargetOS()
		gotToolchain = ctx.Toolchain()
	})
	tc := toolchain.GetBuiltinHost()
	if err := BindEvalClean(BindLifecycleInput{
		Facts: BindPhaseFacts{
			Phase:     BindPhaseClean,
			Name:      "//app",
			Package:   pkg,
			Dirs:      PkgDirs{SourceDir: srcDir, BuildDir: "/build"},
			Platform:  Platform{OS: "none"},
			Toolchain: tc,
		},
	}); err != nil {
		t.Fatalf("BindEvalClean: %v", err)
	}
	if gotBuildDir != "/build" {
		t.Fatalf("CleanContext.BuildDir() = %q, want /build", gotBuildDir)
	}
	if gotTargetOS != "none" {
		t.Fatalf("CleanContext.TargetOS() = %q, want none", gotTargetOS)
	}
	if gotToolchain != tc {
		t.Fatalf("CleanContext.Toolchain() = %v, want %v", gotToolchain, tc)
	}
}

func TestBindEvalCleanWithoutToolchainFailsOnlyWhenAsked(t *testing.T) {
	pkg := NewPackage().SetName("//app")
	srcDir := t.TempDir()
	pkg.OnClean(func(ctx *CleanContext) {
		_ = ctx.BuildDir()
	})
	if err := BindEvalClean(BindLifecycleInput{
		Facts: BindPhaseFacts{
			Phase:    BindPhaseClean,
			Name:     "//app",
			Package:  pkg,
			Dirs:     PkgDirs{SourceDir: srcDir, BuildDir: "/build"},
			Platform: Platform{OS: "none"},
		},
	}); err != nil {
		t.Fatalf("BindEvalClean without toolchain: %v", err)
	}
}

func TestBindEvalConfigureDepsSuppliesPlatform(t *testing.T) {
	pkg := NewPackage().SetName("//app")
	srcDir := t.TempDir()
	var gotTargetOS, gotSourceDir string
	pkg.OnConfigureDeps(func(ctx *DepConfigContext) {
		gotTargetOS = ctx.TargetOS()
		gotSourceDir = ctx.SourceDir()
	})
	if _, err := BindEvalConfigureDeps(BindConfigureDepsInput{
		Facts: BindPhaseFacts{
			Phase:    BindPhaseConfigureDeps,
			Name:     "//app",
			Package:  pkg,
			Dirs:     PkgDirs{SourceDir: srcDir},
			Platform: Platform{OS: "none"},
		},
	}); err != nil {
		t.Fatalf("BindEvalConfigureDeps: %v", err)
	}
	if gotTargetOS != "none" {
		t.Fatalf("DepConfigContext.TargetOS() = %q, want none", gotTargetOS)
	}
	if gotSourceDir != srcDir {
		t.Fatalf("DepConfigContext.SourceDir() = %q, want %q", gotSourceDir, srcDir)
	}
}

func TestBindBuildHostFactsFlowFromPhaseState(t *testing.T) {
	pkg := NewPackage().SetName("//app")
	calls := 0
	res, err := BindEvalBuild(BindBuildInput{
		Facts: BindPhaseFacts{
			Phase:    BindPhaseBuild,
			Name:     "//app",
			Package:  pkg,
			Dirs:     PkgDirs{SourceDir: t.TempDir()},
			Platform: Platform{OS: "linux"},
			Host: BindHostFacts{
				ActiveProfile: "default",
				ProjectRoot:   "/project",
				OptionSource: func(name string) string {
					calls++
					return "shared:" + name
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("BindEvalBuild: %v", err)
	}
	if res.Ctx.ActiveProfile() != "default" || res.Ctx.ProjectRoot() != "/project" {
		t.Fatalf("host facts = profile %q root %q", res.Ctx.ActiveProfile(), res.Ctx.ProjectRoot())
	}
	if got := res.Ctx.OptionSource(" flavor "); got != "shared:flavor" || calls != 1 {
		t.Fatalf("OptionSource = %q calls=%d", got, calls)
	}
}
