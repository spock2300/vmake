package build

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestBuildJobResolvesDistinctPlatformGroups(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell tool probe")
	}
	dir := t.TempDir()
	probeLog := filepath.Join(dir, "probe.log")
	probe := filepath.Join(dir, "probe.sh")
	quoted := strings.ReplaceAll(probeLog, "'", "'\\''")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> '" + quoted + "'\nprintf 'fake version\\n'\n"
	if err := os.WriteFile(probe, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	tc := &toolchain.Toolchain{Name: "probe", Tools: toolchain.Tools{CC: probe, CXX: probe, AR: probe}}
	dirs := map[string]*api.PkgDirs{
		"p": {RecipeDir: filepath.Join(dir, "p"), BuildDir: filepath.Join(dir, "p", "build")},
		"q": {RecipeDir: filepath.Join(dir, "q"), BuildDir: filepath.Join(dir, "q", "build")},
	}
	packages := map[string]*api.Package{
		"p": api.NewPackage(),
		"q": api.NewPackage(),
	}
	targets := map[string]map[string]*api.Target{
		"p": {"p": makeTargetWithDeps("p").SetKind(api.TargetVoid)},
		"q": {"q": makeTargetWithDeps("q").SetKind(api.TargetVoid)},
	}
	graph, err := NewBuildGraph(targets, nil)
	if err != nil {
		t.Fatal(err)
	}
	env := testBuildEnv(dirs, packages, map[string]*toolchain.Toolchain{"p": tc, "q": tc}, NewSession(nil), dir)
	for name, platform := range map[string]api.Platform{"p": {OS: "linux"}, "q": {OS: "windows"}} {
		spec := env.Packages[name]
		spec.Platform = platform
		env.Packages[name] = spec
	}
	job := testBuildJob(graph, tc, env, api.ResolveBuildAxes(nil), api.Platform{OS: "none"}, false)
	sched, err := job.Run()
	if err != nil {
		t.Fatal(err)
	}
	if sched.profileFor("p") == sched.profileFor("q") {
		t.Fatal("distinct platform packages unexpectedly shared one toolProfile")
	}
	if sched.profileFor("p") == sched.defaultProfile || sched.profileFor("q") == sched.defaultProfile {
		t.Fatal("overridden platform packages unexpectedly reused defaultProfile")
	}
	data, err := os.ReadFile(probeLog)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(data), "--version"); got != 6 {
		t.Fatalf("tool probes = %d, want 6 (base plus two platform groups):\n%s", got, data)
	}
}

func TestBuildJobSingleSchedulerSharesCachesAcrossProfiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell compiler wrapper")
	}
	dir := t.TempDir()
	writeAssemblyFixture(t, dir, "host_tool.c", "int host_helper(void) { return 7; }\n")
	writeAssemblyFixture(t, dir, "app.c", "int main(void) { return 0; }\n")

	hostTarget := makeTargetWithDeps("htool").SetKind(api.TargetStatic).AddFiles("host_tool.c")
	appTarget := makeTargetWithDeps("app", "//host:htool").SetKind(api.TargetBinary).AddFiles("app.c")
	native := nativeTestScheduler(t, dir, makeTargetWithDeps("probe"))
	baseTC := native.defaultProfile.toolchain

	graph, err := NewBuildGraph(
		map[string]map[string]*api.Target{
			"//host": {"htool": hostTarget},
			"//app":  {"app": appTarget},
		},
		map[string]PkgBuildMeta{
			"//host": {Container: "//", Host: true},
			"//app":  {Container: "//", Deps: []string{"//host"}},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	genRuns := 0
	hostPkg := api.BindNewTestPackage("//host", "")
	hostPkg.OnBuild(func(ctx *api.BuildContext) {
		ctx.GenerateFile("gen.txt", func() ([]byte, error) {
			genRuns++
			return []byte("ok\n"), nil
		})
	})
	hostRes, err := api.BindEvalBuild(api.BindBuildInput{
		WorkDir: dir,
		Facts: api.BindPhaseFacts{
			Phase:     api.BindPhaseBuild,
			Name:      "//host",
			Package:   hostPkg,
			Dirs:      api.PkgDirs{RecipeDir: dir, BuildDir: filepath.Join(dir, "build-host")},
			Platform:  api.Platform{OS: runtime.GOOS},
			Toolchain: baseTC,
		},
	})
	if err != nil {
		t.Fatalf("BindEvalBuild: %v", err)
	}
	hostCtx := hostRes.Ctx
	dirs := map[string]*api.PkgDirs{
		"//host": {RecipeDir: dir, BuildDir: filepath.Join(dir, "build-host")},
		"//app":  {RecipeDir: dir, BuildDir: filepath.Join(dir, "build-app")},
	}
	env := testBuildEnv(dirs, testBuildPackages(dirs), map[string]*toolchain.Toolchain{
		"//host": baseTC,
		"//app":  baseTC,
	}, NewSession(nil), dir)
	hostSpec := env.Packages["//host"]
	hostSpec.BuildCtx = hostCtx
	hostSpec.Host = true
	env.Packages["//host"] = hostSpec

	job := testBuildJob(graph, baseTC, env, api.ResolveBuildAxes(nil), api.Platform{OS: runtime.GOOS}, false)
	sched, err := job.Run()
	if err != nil {
		t.Fatalf("BuildJob.Run: %v", err)
	}
	if genRuns != 1 {
		t.Fatalf("host package generator ran %d times, want 1", genRuns)
	}
	if sched.profileFor("//host") == sched.profileFor("//app") {
		t.Fatal("host and target packages must use distinct toolProfiles")
	}
	if len(sched.ccWriter.commands) != 2 {
		t.Fatalf("single scheduler recorded %d compile commands, want 2", len(sched.ccWriter.commands))
	}
	if !sched.pkgGenerated["//host"] || !sched.pkgGenerated["//app"] {
		t.Fatalf("single scheduler pkgGenerated = %v, want both packages marked", sched.pkgGenerated)
	}
}

func evalTestBuildContext(t *testing.T, pkgName string, dirs api.PkgDirs, onBuild func(*api.BuildContext)) *api.BuildContext {
	t.Helper()
	if err := os.MkdirAll(dirs.RecipeDir, 0755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", dirs.RecipeDir, err)
	}
	pkg := api.BindNewTestPackage(pkgName, "")
	if onBuild != nil {
		pkg.OnBuild(onBuild)
	}
	res, err := api.BindEvalBuild(api.BindBuildInput{
		WorkDir: dirs.RecipeDir,
		Facts: api.BindPhaseFacts{
			Phase:    api.BindPhaseBuild,
			Name:     pkgName,
			Package:  pkg,
			Dirs:     dirs,
			Platform: api.Platform{OS: runtime.GOOS},
		},
	})
	if err != nil {
		t.Fatalf("BindEvalBuild(%s): %v", pkgName, err)
	}
	return res.Ctx
}

func TestApplyExplicitStagingDir(t *testing.T) {
	root := t.TempDir()
	recipeDir := filepath.Join(root, "lib")
	buildDir := filepath.Join(root, "build")
	defaultStaging := filepath.Join(root, "default-install")
	customAbs := filepath.Join(root, "custom-stage")
	dirs := api.PkgDirs{RecipeDir: recipeDir, BuildDir: buildDir, StagingDir: defaultStaging}

	bcDefault := evalTestBuildContext(t, "//lib", dirs, func(ctx *api.BuildContext) {})
	bcAbs := evalTestBuildContext(t, "//lib", dirs, func(ctx *api.BuildContext) {
		ctx.SetStagingDir(customAbs)
	})
	bcRel := evalTestBuildContext(t, "//lib", dirs, func(ctx *api.BuildContext) {
		ctx.SetStagingDir("staging")
	})

	readyLayout := &PackageLayout{
		Dirs:     dirs,
		BuildKey: "layout-key",
		Platform: api.Platform{OS: "linux"},
		Ready:    true,
	}

	t.Run("explicit_absolute_initializes_from_layout", func(t *testing.T) {
		spec := PackageSpec{Layout: readyLayout}
		if !ApplyExplicitStagingDir(&spec, bcAbs) {
			t.Fatal("ApplyExplicitStagingDir = false, want true")
		}
		if spec.BuildCtx != nil {
			t.Fatal("ApplyExplicitStagingDir must not attach BuildCtx to PackageSpec")
		}
		if spec.Info == nil {
			t.Fatal("spec.Info = nil, want initialized PkgInfo")
		}
		if spec.Info.RecipeDir != recipeDir || spec.Info.BuildDir != buildDir || spec.Info.BuildKey != "layout-key" {
			t.Fatalf("unexpected PkgInfo fields: %+v", spec.Info)
		}
		if spec.Info.StagingDir != customAbs {
			t.Fatalf("StagingDir = %q, want %q", spec.Info.StagingDir, customAbs)
		}
	})

	t.Run("explicit_relative_resolves_under_build_dir", func(t *testing.T) {
		spec := PackageSpec{Layout: readyLayout}
		if !ApplyExplicitStagingDir(&spec, bcRel) {
			t.Fatal("ApplyExplicitStagingDir = false, want true")
		}
		want := filepath.Join(buildDir, "staging")
		if spec.Info == nil || spec.Info.StagingDir != want {
			t.Fatalf("StagingDir = %v, want %q", spec.Info, want)
		}
	})

	t.Run("default_non_explicit_leaves_spec_untouched", func(t *testing.T) {
		specNil := PackageSpec{Layout: readyLayout}
		if ApplyExplicitStagingDir(&specNil, bcDefault) {
			t.Fatal("ApplyExplicitStagingDir(default) = true, want false")
		}
		if specNil.Info != nil {
			t.Fatalf("spec.Info = %+v, want nil", specNil.Info)
		}

		orig := &PkgInfo{
			PkgDirs:  api.PkgDirs{RecipeDir: recipeDir, BuildDir: buildDir, StagingDir: defaultStaging},
			BuildKey: "existing-key",
		}
		specExisting := PackageSpec{Layout: readyLayout, Info: orig}
		if ApplyExplicitStagingDir(&specExisting, bcDefault) {
			t.Fatal("ApplyExplicitStagingDir(default, existing Info) = true, want false")
		}
		if specExisting.Info != orig || specExisting.Info.StagingDir != defaultStaging {
			t.Fatalf("existing Info unexpectedly changed: %+v", specExisting.Info)
		}
	})

	t.Run("preserves_existing_info_fields_and_clones", func(t *testing.T) {
		orig := &PkgInfo{
			PkgDirs: api.PkgDirs{
				RecipeDir:  filepath.Join(root, "existing-recipe"),
				BuildDir:   filepath.Join(root, "existing-build"),
				StagingDir: filepath.Join(root, "existing-stage"),
			},
			BuildKey: "existing-key",
		}
		for _, tc := range []struct {
			name   string
			layout *PackageLayout
		}{
			{"with_different_layout", readyLayout},
			{"with_nil_layout", nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				spec := PackageSpec{Layout: tc.layout, Info: orig}
				if !ApplyExplicitStagingDir(&spec, bcAbs) {
					t.Fatal("ApplyExplicitStagingDir = false, want true")
				}
				if spec.Info == orig {
					t.Fatal("ApplyExplicitStagingDir mutated existing *PkgInfo in place instead of cloning")
				}
				if orig.StagingDir != filepath.Join(root, "existing-stage") {
					t.Fatalf("caller PkgInfo.StagingDir was mutated to %q", orig.StagingDir)
				}
				if spec.Info.RecipeDir != orig.RecipeDir || spec.Info.BuildDir != orig.BuildDir || spec.Info.BuildKey != orig.BuildKey {
					t.Fatalf("existing PkgInfo fields were not preserved: got %+v, want recipe/build/key from %+v", spec.Info, orig)
				}
				if spec.Info.StagingDir != customAbs {
					t.Fatalf("StagingDir = %q, want %q", spec.Info.StagingDir, customAbs)
				}
			})
		}
	})

	t.Run("unready_layout_keeps_pkginfo_ready_contract", func(t *testing.T) {
		unready := &PackageLayout{
			Dirs:     dirs,
			BuildKey: "unready-key",
			Ready:    false,
		}
		spec := PackageSpec{Layout: unready}
		if !ApplyExplicitStagingDir(&spec, bcAbs) {
			t.Fatal("ApplyExplicitStagingDir = false, want true")
		}
		if spec.Info == nil || spec.Info.RecipeDir != recipeDir || spec.Info.BuildDir != "" || spec.Info.BuildKey != "" || spec.Info.StagingDir != customAbs {
			t.Fatalf("unready PkgInfo = %+v, want RecipeDir=%q BuildDir=\"\" BuildKey=\"\" StagingDir=%q", spec.Info, recipeDir, customAbs)
		}
	})

	t.Run("nil_and_empty_boundaries", func(t *testing.T) {
		if ApplyExplicitStagingDir(nil, bcAbs) {
			t.Fatal("nil spec must return false")
		}
		specNilBC := PackageSpec{Layout: readyLayout}
		if ApplyExplicitStagingDir(&specNilBC, nil) || specNilBC.Info != nil {
			t.Fatalf("nil bc must return false and leave Info nil: %+v", specNilBC.Info)
		}
		specNilLayout := PackageSpec{}
		if ApplyExplicitStagingDir(&specNilLayout, bcAbs) || specNilLayout.Info != nil {
			t.Fatalf("nil layout with nil Info must return false: %+v", specNilLayout.Info)
		}
		specZeroLayout := PackageSpec{Layout: &PackageLayout{}}
		if ApplyExplicitStagingDir(&specZeroLayout, bcAbs) || specZeroLayout.Info != nil {
			t.Fatalf("zero layout with nil Info must return false: %+v", specZeroLayout.Info)
		}
	})
}

func TestNormalizePackageSpecExplicitStagingDir(t *testing.T) {
	root := t.TempDir()
	recipeDir := filepath.Join(root, "lib")
	buildDir := filepath.Join(root, "build")
	defaultStaging := filepath.Join(root, "default-install")
	dirs := api.PkgDirs{RecipeDir: recipeDir, BuildDir: buildDir, StagingDir: defaultStaging}
	layout := &PackageLayout{Dirs: dirs, BuildKey: "k1", Ready: true}

	bcDefault := evalTestBuildContext(t, "//lib", dirs, func(ctx *api.BuildContext) {})
	bcRel := evalTestBuildContext(t, "//lib", dirs, func(ctx *api.BuildContext) {
		ctx.SetStagingDir("staging")
	})

	gotDefault := normalizePackageSpec("//lib", PackageSpec{Layout: layout, BuildCtx: bcDefault}, nil, api.Platform{OS: "linux"})
	if gotDefault.Info == nil || gotDefault.Info.StagingDir != defaultStaging {
		t.Fatalf("default staging = %+v, want %q", gotDefault.Info, defaultStaging)
	}

	gotRel := normalizePackageSpec("//lib", PackageSpec{Layout: layout, BuildCtx: bcRel}, nil, api.Platform{OS: "linux"})
	wantRel := filepath.Join(buildDir, "staging")
	if gotRel.Info == nil || gotRel.Info.StagingDir != wantRel {
		t.Fatalf("relative explicit staging = %+v, want %q", gotRel.Info, wantRel)
	}

	orig := &PkgInfo{
		PkgDirs:  api.PkgDirs{RecipeDir: recipeDir, BuildDir: buildDir, StagingDir: defaultStaging},
		BuildKey: "preexisting",
	}
	gotExisting := normalizePackageSpec("//lib", PackageSpec{Info: orig, BuildCtx: bcRel}, nil, api.Platform{OS: "linux"})
	if gotExisting.Info == orig {
		t.Fatal("normalizePackageSpec mutated caller *PkgInfo in place")
	}
	if orig.StagingDir != defaultStaging {
		t.Fatalf("caller StagingDir mutated to %q", orig.StagingDir)
	}
	if gotExisting.Info.BuildKey != "preexisting" || gotExisting.Info.StagingDir != wantRel {
		t.Fatalf("normalized preexisting Info = %+v, want BuildKey=preexisting StagingDir=%q", gotExisting.Info, wantRel)
	}
}
