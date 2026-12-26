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
	pkg := NewPackage().setName("//app")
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
		{"build/platform", BindPhaseBuild, func(f *BindPhaseFacts) { f.Platform = Platform{} }, "Platform.OS"},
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
	pkg := NewPackage().setName("//data")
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
	state, err := BindNewPhaseState(testBuildFacts(NewPackage().setName("//app"), "//app", "/src", "/build"))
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
	facts := testBuildFacts(NewPackage().setName("//app"), "//app", t.TempDir(), t.TempDir())
	if err := BindEvalClean(BindLifecycleInput{Facts: facts}); err == nil {
		t.Error("clean accepted build facts")
	}
	if _, err := BindEvalConfigureDeps(BindConfigureDepsInput{Facts: facts}); err == nil {
		t.Error("configure-deps accepted build facts")
	}
	cleanFacts := facts
	cleanFacts.Phase = BindPhaseClean
	if _, err := BindEvalBuild(BindBuildInput{Facts: cleanFacts}); err == nil {
		t.Error("build accepted clean facts")
	}
}

func TestBindEvalCleanSuppliesPhaseFacts(t *testing.T) {
	pkg := NewPackage().setName("//app")
	srcDir := t.TempDir()
	var gotBuildDir, gotTargetOS, gotToolchainName string
	pkg.OnClean(func(ctx *CleanContext) {
		gotBuildDir = ctx.BuildDir()
		gotTargetOS = ctx.TargetOS()
		gotToolchainName = ctx.ToolchainName()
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
	if gotToolchainName != tc.Name {
		t.Fatalf("CleanContext.ToolchainName() = %q, want %q", gotToolchainName, tc.Name)
	}
}

func TestBindEvalCleanWithoutToolchainFailsOnlyWhenAsked(t *testing.T) {
	pkg := NewPackage().setName("//app")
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
	pkg := NewPackage().setName("//app")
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
	pkg := NewPackage().setName("//app")
	calls := 0
	res, err := BindEvalBuild(BindBuildInput{
		Facts: BindPhaseFacts{
			Phase:    BindPhaseBuild,
			Name:     "//app",
			Package:  pkg,
			Dirs:     PkgDirs{SourceDir: t.TempDir()},
			Platform: Platform{OS: "linux"},
			Host: BindHostFacts{
				ProjectRoot: "/project",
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
	if res.Ctx.ProjectRoot() != "/project" {
		t.Fatalf("host facts = root %q", res.Ctx.ProjectRoot())
	}
	if got := res.Ctx.OptionSource(" flavor "); got != "shared:flavor" || calls != 1 {
		t.Fatalf("OptionSource = %q calls=%d", got, calls)
	}
	act := BindNewActionContext(res.Ctx, "", "")
	if act.ProjectRoot() != "/project" || act.OptionSource(" flavor ") != "shared:flavor" || calls != 2 {
		t.Fatalf("ActionContext host facts = root %q calls=%d", act.ProjectRoot(), calls)
	}
}
