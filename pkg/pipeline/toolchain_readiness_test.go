package pipeline

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/spock2300/vmake/internal/storage"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func readinessTestToolchainName(t *testing.T, prefix string) string {
	t.Helper()
	return prefix + "-" + storage.OwnerKey(t.TempDir())[:12]
}

func registerReadinessRepo(t *testing.T, defs map[string]string) string {
	t.Helper()
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	for rel, data := range defs {
		path := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	name := storage.OwnerKey(root)[:12] + "-" + filepath.Base(t.Name())
	toolchain.BindRegisterRepoNamed(toolchain.GetManager(), "rtrepo-"+name, repo, filepath.Join(root, "toolchains"))
	return repo
}

func registerPipelineToolchain(t *testing.T, prefix string, tools toolchain.Tools) string {
	t.Helper()
	name := prefix + "-" + storage.OwnerKey(t.TempDir())[:12]
	tc := &toolchain.Toolchain{Name: name, Tools: tools}
	if err := toolchain.GetManager().RegisterToolchain(name, tc); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestResolveUnitToolchainBindingSharedLogic(t *testing.T) {
	missingTC := registerPipelineToolchain(t, "rt-binding-missing", toolchain.Tools{
		CC: "/missing/cc", CXX: "/missing/cxx", AR: "/missing/ar", LD: "/missing/ld", OBJCOPY: "/missing/objcopy",
	})
	healthyTC := registerPipelineToolchain(t, "rt-binding-healthy", toolchain.Tools{
		CC: "/bin/cc", CXX: "/bin/cxx", AR: "/bin/ar", LD: "/bin/ld",
	})
	root := t.TempDir()
	r := resolver.NewResolver(nil, root)
	facts := newStaticPackageFacts()
	facts.hostFlags["//host"] = true
	facts.compilerIndependent["//image"] = true
	for _, name := range []string{"//chip", "//image", "//host"} {
		node := localNode(name)
		node.Source.Dir = root
		r.Graph().Packages[name] = node
		cc := api.NewConfigContextWithPackage(name, node.Pkg)
		cc.ToolchainOption()
		facts.options[name] = api.BindConfigOptions(cc)
	}
	r.Graph().Order = []string{"//chip", "//image", "//host"}
	r.Graph().Roots = []string{"//chip"}
	ctx := &RuntimeContext{Config: emptyConfig(), Resolver: r, DepGraph: r.Graph(), staticFacts: facts}
	ctx.Config.Global.Toolchain = missingTC
	ctx.Workspace()
	config.SetEntry(ctx.Config, "//chip", &config.EntryConfig{Options: map[string]any{api.ToolchainOptionName: healthyTC}})

	for _, tc := range []struct {
		name       string
		needed     NeededSet
		override   string
		wantName   string
		wantDemand build.ToolDemand
		wantLimit  build.ToolDemand
	}{
		{"empty", nil, "", missingTC, build.CompilerTools, build.CompilerTools},
		{"single ordinary with package override", NeededSet{"//chip": true}, "", missingTC, build.CompilerTools, build.CompilerTools},
		{"single compiler independent", NeededSet{"//image": true}, "", missingTC, build.NoCompilerTools, build.NoCompilerTools},
		{"mixed default-only independent", NeededSet{"//chip": true, "//image": true}, "", missingTC, build.NoCompilerTools, build.NoCompilerTools},
		{"host optional", NeededSet{"//host": true}, "", missingTC, build.HostCompilerOptional, build.CompilerTools},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reqCtx := *ctx
			reqCtx.ToolchainOverride = tc.override
			ec := evaluateForPackages(&reqCtx, tc.needed)
			binding := resolveUnitToolchainBinding(&reqCtx, tc.needed, ec)
			if binding.Name != tc.wantName || binding.Demand != tc.wantDemand || binding.GraphLimit != tc.wantLimit {
				t.Fatalf("binding = %+v, want name=%s demand=%v limit=%v", binding, tc.wantName, tc.wantDemand, tc.wantLimit)
			}
			cfg, err := resolveBuildConfigForNeeded(&reqCtx, tc.needed, definitionOnly)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.TcName != binding.Name || cfg.toolDemand != binding.Demand || cfg.defaultCompilerLimit != binding.GraphLimit {
				t.Fatalf("resolved cfg = %s/%v/%v, binding = %+v", cfg.TcName, cfg.toolDemand, cfg.defaultCompilerLimit, binding)
			}
			if fromCfg := unitToolchainBindingFromConfig(cfg); fromCfg != binding {
				t.Fatalf("binding from cfg = %+v, want %+v", fromCfg, binding)
			}
		})
	}
}

func TestReadinessPreSelectionChecksAllUnitsAndFoldsSelectedCheck(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	healthyTC := registerPipelineToolchain(t, "rt-pre-healthy", toolchain.Tools{CC: exe, CXX: exe, AR: exe, LD: exe})
	missingObjcopy := filepath.Join(t.TempDir(), "absent-objcopy")
	missingTC := registerPipelineToolchain(t, "rt-pre-missing", toolchain.Tools{CC: exe, CXX: exe, AR: exe, LD: exe, OBJCOPY: missingObjcopy})
	mgr := toolchain.GetManager()
	healthy, err := mgr.GetToolchain(healthyTC)
	if err != nil {
		t.Fatal(err)
	}
	missing, err := mgr.GetToolchain(missingTC)
	if err != nil {
		t.Fatal(err)
	}

	makeInspection := func(unitTCName string, unitTC *toolchain.Toolchain, pkgTC string) *Inspection {
		return &Inspection{
			TcName:            unitTCName,
			Tc:                unitTC,
			defaultToolDemand: build.CompilerTools,
			defaultToolLimit:  build.CompilerTools,
			needed:            NeededSet{"//app": true},
			names:             []string{"//app"},
			nameSet:           map[string]bool{"//app": true},
			packageToolchains: map[string]*toolchain.Toolchain{"//app": mustToolchain(t, pkgTC)},
			packagePlatforms:  map[string]api.Platform{},
		}
	}

	t.Run("unselected unit check attributes missing default binding", func(t *testing.T) {
		bootInsp := makeInspection(healthyTC, healthy, healthyTC)
		appCfg := &buildConfig{TcName: missingTC, Tc: missing, toolDemand: build.CompilerTools, defaultCompilerLimit: build.CompilerTools, Platform: api.Platform{OS: runtime.GOOS}}
		resolved := &config.ResolvedProjectConfig{MultiUnit: true, UnitOrder: []string{"boot", "app"}}
		plan := &MultiUnitPlan{
			Resolved: resolved,
			Units: map[string]*BuildUnitState{
				"boot": {Name: "boot", Prelude: &buildPrelude{cfg: &buildConfig{TcName: healthyTC, Tc: healthy, toolDemand: build.CompilerTools, defaultCompilerLimit: build.CompilerTools, Platform: api.Platform{OS: runtime.GOOS}}}},
				"app":  {Name: "app", Prelude: &buildPrelude{cfg: appCfg}},
			},
		}
		ui := &UnitInspection{Name: "boot", Inspection: bootInsp}
		p := &ProjectInspection{
			MultiUnit:  true,
			ConfigFile: "configs/default.json",
			Resolved:   resolved,
			Units:      []*UnitInspection{ui},
			UnitMap:    map[string]*UnitInspection{"boot": ui},
			plan:       plan,
		}
		readiness := p.ToolchainReadiness()
		if readiness.PreSelection.Status != "missing" || !strings.Contains(readiness.PreSelection.Reason, `unit "app"`) || !strings.Contains(readiness.PreSelection.Reason, "OBJCOPY") {
			t.Fatalf("preSelection = %+v", readiness.PreSelection)
		}
		if len(readiness.PreSelection.Checks) != 2 {
			t.Fatalf("checks = %+v", readiness.PreSelection.Checks)
		}
		bootCheck, appCheck := readiness.PreSelection.Checks[0], readiness.PreSelection.Checks[1]
		if bootCheck.Unit != "boot" || !bootCheck.Selected || bootCheck.Status != "available" ||
			bootCheck.Demand.Kind != "executables" || len(bootCheck.Tools) != 4 {
			t.Fatalf("boot check = %+v", bootCheck)
		}
		if appCheck.Unit != "app" || appCheck.Selected || appCheck.Status != "missing" ||
			appCheck.Demand.Kind != "executables" || !strings.Contains(appCheck.Reason, "OBJCOPY") ||
			appCheck.Toolchain.Name != missingTC {
			t.Fatalf("app check = %+v", appCheck)
		}
		if len(readiness.Units) != 1 || readiness.Units[0].Name != "boot" || readiness.Units[0].Status != "available" {
			t.Fatalf("units = %+v", readiness.Units)
		}
	})

	t.Run("selected check folds into missing unit status", func(t *testing.T) {
		bootInsp := makeInspection(missingTC, missing, healthyTC)
		resolved := &config.ResolvedProjectConfig{MultiUnit: true, UnitOrder: []string{"boot"}}
		plan := &MultiUnitPlan{
			Resolved: resolved,
			Units:    map[string]*BuildUnitState{"boot": {Name: "boot", Prelude: &buildPrelude{cfg: &buildConfig{TcName: missingTC, Tc: missing, toolDemand: build.CompilerTools, defaultCompilerLimit: build.CompilerTools, Platform: api.Platform{OS: runtime.GOOS}}}}},
		}
		ui := &UnitInspection{Name: "boot", Inspection: bootInsp}
		p := &ProjectInspection{
			MultiUnit:  true,
			ConfigFile: "configs/default.json",
			Resolved:   resolved,
			Units:      []*UnitInspection{ui},
			UnitMap:    map[string]*UnitInspection{"boot": ui},
			plan:       plan,
		}
		readiness := p.ToolchainReadiness()
		if len(readiness.Units) != 1 {
			t.Fatalf("units = %+v", readiness.Units)
		}
		unit := readiness.Units[0]
		if readiness.PreSelection.Status != "missing" || !strings.Contains(readiness.PreSelection.Reason, `unit "boot"`) {
			t.Fatalf("preSelection = %+v", readiness.PreSelection)
		}
		if unit.Packages[0].Status != "available" || unit.Status != "missing" || !strings.Contains(unit.Reason, "OBJCOPY") {
			t.Fatalf("folded unit = %+v", unit)
		}
	})

	t.Run("compiler-independent default binding only needs definition", func(t *testing.T) {
		insp := makeInspection(missingTC, missing, healthyTC)
		insp.defaultToolDemand = build.NoCompilerTools
		insp.defaultToolLimit = build.NoCompilerTools
		readiness := (&ProjectInspection{Units: []*UnitInspection{{Name: "default", Inspection: insp}}}).ToolchainReadiness()
		if len(readiness.PreSelection.Checks) != 1 {
			t.Fatalf("checks = %+v", readiness.PreSelection.Checks)
		}
		check := readiness.PreSelection.Checks[0]
		if check.Status != "available" || check.Demand.Kind != "definition" || len(check.Tools) != 0 || len(check.Demand.RequiredTools) != 0 {
			t.Fatalf("definition check = %+v", check)
		}
	})
}

func mustToolchain(t *testing.T, name string) *toolchain.Toolchain {
	t.Helper()
	tc, err := toolchain.GetManager().GetToolchain(name)
	if err != nil {
		t.Fatal(err)
	}
	return tc
}

func readinessInstallTool(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

func readinessInstallToolNames() []string {
	return []string{
		readinessInstallTool("rt-inst-cc"),
		readinessInstallTool("rt-inst-cxx"),
		readinessInstallTool("rt-inst-ar"),
		readinessInstallTool("rt-inst-ld"),
	}
}

func createInstallTestRepoToolchain(t *testing.T, name string, installed bool, complete bool) {
	t.Helper()
	host := runtime.GOOS + "/" + runtime.GOARCH
	repo := filepath.Join(t.TempDir(), "repo")
	tools := readinessInstallToolNames()
	def := `{
  "name": "` + name + `",
  "version": "1",
  "tools": {"cc": "` + tools[0] + `", "cxx": "` + tools[1] + `", "ar": "` + tools[2] + `", "ld": "` + tools[3] + `"},
  "installations": {"` + host + `": {"method": "lfs", "file": "fixture.zip", "root_dir": "."}}
}`
	path := filepath.Join(repo, "inst", "toolchain.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(def), 0o644); err != nil {
		t.Fatal(err)
	}
	toolchainsDir := filepath.Join(t.TempDir(), "toolchains")
	if installed {
		installDir := filepath.Join(toolchainsDir, runtime.GOOS, runtime.GOARCH, name, "1")
		if complete {
			bin := filepath.Join(installDir, "bin")
			if err := os.MkdirAll(bin, 0o755); err != nil {
				t.Fatal(err)
			}
			for _, tool := range tools {
				if err := os.WriteFile(filepath.Join(bin, tool), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
		} else if err := os.MkdirAll(installDir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	toolchain.BindRegisterRepoNamed(toolchain.GetManager(), "rtinst-"+name, repo, toolchainsDir)
}

func TestReadinessInstallationStates(t *testing.T) {
	pathDir := t.TempDir()
	for _, tool := range readinessInstallToolNames() {
		if err := os.WriteFile(filepath.Join(pathDir, tool), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", pathDir)

	requiredName := readinessTestToolchainName(t, "rt-inst-required")
	createInstallTestRepoToolchain(t, requiredName, false, false)
	inspectionFor := func(name string) (*Inspection, *toolchain.Toolchain) {
		tc := mustToolchain(t, name)
		return &Inspection{
			TcName:            name,
			Tc:                tc,
			needed:            NeededSet{"//app": true},
			names:             []string{"//app"},
			nameSet:           map[string]bool{"//app": true},
			packageToolchains: map[string]*toolchain.Toolchain{"//app": tc},
		}, tc
	}
	insp, _ := inspectionFor(requiredName)
	pkg := insp.readinessPackage("//app", runtime.GOOS, "")
	if pkg.Demand.Kind != "executables" || pkg.Status != "indeterminate" || !strings.Contains(pkg.Reason, "requires installation") {
		t.Fatalf("required package = %+v", pkg)
	}
	if pkg.Toolchain.Installation == nil || pkg.Toolchain.Installation.State != "required" || pkg.Toolchain.Installation.Method != "lfs" {
		t.Fatalf("required installation = %+v", pkg.Toolchain.Installation)
	}
	if len(pkg.Tools) != 4 {
		t.Fatalf("required tools = %+v", pkg.Tools)
	}
	for _, tool := range pkg.Tools {
		if tool.State != "indeterminate" || tool.Source != "install" || tool.ProgramPath != "" || tool.Reason != "installation required" {
			t.Fatalf("required tool = %+v", tool)
		}
	}

	pathWithoutTools := os.Getenv("PATH")
	t.Setenv("PATH", t.TempDir())
	missingPathPkg := insp.readinessPackage("//app", runtime.GOOS, "")
	if missingPathPkg.Status != "indeterminate" || len(missingPathPkg.Tools) != 4 {
		t.Fatalf("required package without PATH tools = %+v", missingPathPkg)
	}
	for _, tool := range missingPathPkg.Tools {
		if tool.State != "indeterminate" || tool.Source != "install" || tool.ProgramPath != "" || tool.Reason != "installation required" {
			t.Fatalf("required tool without PATH tools = %+v", tool)
		}
	}
	t.Setenv("PATH", pathWithoutTools)

	imageCtx := &RuntimeContext{Config: emptyConfig(), staticFacts: newStaticPackageFacts()}
	imageCtx.staticFacts.compilerIndependent["//image"] = true
	imageCtx.Workspace()
	imageInsp := &Inspection{
		ctx:               imageCtx,
		TcName:            requiredName,
		Tc:                mustToolchain(t, requiredName),
		needed:            NeededSet{"//image": true},
		names:             []string{"//image"},
		nameSet:           map[string]bool{"//image": true},
		packageToolchains: map[string]*toolchain.Toolchain{"//image": mustToolchain(t, requiredName)},
	}
	imagePkg := imageInsp.readinessPackage("//image", runtime.GOOS, "")
	if imagePkg.Demand.Kind != "definition" || imagePkg.Status != "available" || imagePkg.Toolchain.Installation == nil || imagePkg.Toolchain.Installation.State != "required" {
		t.Fatalf("definition package with required installation = %+v", imagePkg)
	}

	emptyName := readinessTestToolchainName(t, "rt-inst-empty")
	createInstallTestRepoToolchain(t, emptyName, true, false)
	emptyInsp, _ := inspectionFor(emptyName)
	emptyPkg := emptyInsp.readinessPackage("//app", runtime.GOOS, "")
	if emptyPkg.Status != "missing" || emptyPkg.Toolchain.Installation == nil || emptyPkg.Toolchain.Installation.State != "installed" {
		t.Fatalf("empty installed package = %+v", emptyPkg)
	}
	for _, tool := range emptyPkg.Tools {
		if tool.Source != "install" || tool.State != "missing" {
			t.Fatalf("empty installed tool = %+v", tool)
		}
	}

	completeName := readinessTestToolchainName(t, "rt-inst-complete")
	createInstallTestRepoToolchain(t, completeName, true, true)
	completeInsp, _ := inspectionFor(completeName)
	completePkg := completeInsp.readinessPackage("//app", runtime.GOOS, "")
	if completePkg.Status != "available" || len(completePkg.Tools) != 4 {
		t.Fatalf("complete installed package = %+v", completePkg)
	}
	for _, tool := range completePkg.Tools {
		if tool.Source != "install" || tool.State != "available" || !strings.Contains(tool.ProgramPath, "bin") {
			t.Fatalf("complete installed tool = %+v", tool)
		}
	}

	dynamicName := readinessTestToolchainName(t, "rt-inst-dynamic")
	dynamicTC := &toolchain.Toolchain{Name: dynamicName, Tools: toolchain.Tools{CC: readinessInstallTool("rt-inst-cc"), CXX: readinessInstallTool("rt-inst-cxx"), AR: readinessInstallTool("rt-inst-ar"), LD: readinessInstallTool("rt-inst-ld")}}
	called := false
	toolchain.GetManager().SetOnMissing(dynamicName, func(string) (*toolchain.Toolchain, error) {
		called = true
		return dynamicTC, nil
	})
	if err := toolchain.GetManager().RegisterToolchain(dynamicName, dynamicTC); err != nil {
		t.Fatal(err)
	}
	dynamicInsp, _ := inspectionFor(dynamicName)
	dynamicPkg := dynamicInsp.readinessPackage("//app", runtime.GOOS, "")
	if dynamicPkg.Status != "indeterminate" || dynamicPkg.Toolchain.Installation == nil ||
		dynamicPkg.Toolchain.Installation.State != "indeterminate" ||
		!strings.Contains(dynamicPkg.Reason, "installation state is indeterminate") {
		t.Fatalf("dynamic installation package = %+v", dynamicPkg)
	}
	for _, tool := range dynamicPkg.Tools {
		if tool.State != "indeterminate" || tool.Source != "install" || tool.ProgramPath != "" || tool.Reason != "installation state indeterminate" {
			t.Fatalf("dynamic installation tool = %+v", tool)
		}
	}
	if called {
		t.Fatal("dynamic installation handler was invoked during readiness")
	}
}

func TestReadinessHostIfCompilerRequired(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	healthyTC := registerPipelineToolchain(t, "rt-host-cond-healthy", toolchain.Tools{CC: exe, CXX: exe, AR: exe, LD: exe})
	missingObjcopy := filepath.Join(t.TempDir(), "absent-objcopy")
	missingTC := registerPipelineToolchain(t, "rt-host-cond-missing", toolchain.Tools{CC: exe, CXX: exe, AR: exe, LD: exe, OBJCOPY: missingObjcopy})

	makeInspection := func(pkgTC string, targetsDeclared bool, targets map[string][]TargetFacts) *Inspection {
		return &Inspection{
			TcName:            healthyTC,
			Tc:                mustToolchain(t, healthyTC),
			needed:            NeededSet{"//host": true},
			names:             []string{"//host"},
			nameSet:           map[string]bool{"//host": true},
			packageFacts:      map[string]PackageFacts{"//host": {Host: true}},
			packageToolchains: map[string]*toolchain.Toolchain{"//host": mustToolchain(t, pkgTC)},
			targetsDeclared:   targetsDeclared,
			packageTargets:    targets,
		}
	}

	t.Run("no targets healthy uses effective package toolchain", func(t *testing.T) {
		pkg := makeInspection(healthyTC, false, nil).readinessPackage("//host", runtime.GOOS, "")
		if pkg.Demand.Kind != "indeterminate" || pkg.Status != "indeterminate" || len(pkg.Tools) != 0 {
			t.Fatalf("primary = %+v", pkg)
		}
		if pkg.IfCompilerRequired == nil || pkg.IfCompilerRequired.Status != "available" ||
			pkg.IfCompilerRequired.Demand.Kind != "executables" || len(pkg.IfCompilerRequired.Tools) != 4 {
			t.Fatalf("ifCompilerRequired = %+v", pkg.IfCompilerRequired)
		}
	})
	t.Run("no targets missing objcopy differs from unit default", func(t *testing.T) {
		pkg := makeInspection(missingTC, false, nil).readinessPackage("//host", runtime.GOOS, "")
		if pkg.Demand.Kind != "indeterminate" || pkg.Status != "indeterminate" || len(pkg.Tools) != 0 || pkg.Toolchain.Name != missingTC {
			t.Fatalf("primary = %+v", pkg)
		}
		if pkg.IfCompilerRequired == nil || pkg.IfCompilerRequired.Status != "missing" ||
			!strings.Contains(pkg.IfCompilerRequired.Reason, "OBJCOPY") {
			t.Fatalf("ifCompilerRequired = %+v", pkg.IfCompilerRequired)
		}
		found := false
		for _, tool := range pkg.IfCompilerRequired.Tools {
			if tool.Name == "OBJCOPY" && tool.State == "missing" {
				found = true
			}
		}
		if !found {
			t.Fatalf("ifCompilerRequired tools = %+v", pkg.IfCompilerRequired.Tools)
		}
	})
	t.Run("declared void targets omit conditional", func(t *testing.T) {
		voidTarget := TargetFacts{Target: api.NewTargetRegistry().Target("noop").SetKind(api.TargetVoid)}
		pkg := makeInspection(missingTC, true, map[string][]TargetFacts{"//host": {voidTarget}}).readinessPackage("//host", runtime.GOOS, "")
		if pkg.Demand.Kind != "definition" || pkg.Status != "available" || pkg.IfCompilerRequired != nil {
			t.Fatalf("void host package = %+v", pkg)
		}
	})
	t.Run("declared compile target omits conditional and reports executables", func(t *testing.T) {
		binTarget := TargetFacts{Target: api.NewTargetRegistry().Target("app").SetKind(api.TargetBinary)}
		pkg := makeInspection(missingTC, true, map[string][]TargetFacts{"//host": {binTarget}}).readinessPackage("//host", runtime.GOOS, "")
		if pkg.Demand.Kind != "executables" || pkg.Status != "missing" || pkg.IfCompilerRequired != nil {
			t.Fatalf("compile host package = %+v", pkg)
		}
	})
	t.Run("non-host package omits conditional", func(t *testing.T) {
		insp := &Inspection{
			TcName:            healthyTC,
			Tc:                mustToolchain(t, healthyTC),
			needed:            NeededSet{"//app": true},
			names:             []string{"//app"},
			nameSet:           map[string]bool{"//app": true},
			packageFacts:      map[string]PackageFacts{"//app": {Host: false}},
			packageToolchains: map[string]*toolchain.Toolchain{"//app": mustToolchain(t, healthyTC)},
		}
		pkg := insp.readinessPackage("//app", runtime.GOOS, "")
		if pkg.IfCompilerRequired != nil || pkg.Demand.Kind != "executables" {
			t.Fatalf("non-host package = %+v", pkg)
		}
	})
	t.Run("unavailable dynamic toolchain yields indeterminate conditional", func(t *testing.T) {
		dynamicName := readinessTestToolchainName(t, "rt-host-dynamic")
		healthy := mustToolchain(t, healthyTC)
		insp := &Inspection{
			TcName:            dynamicName,
			Tc:                healthy,
			needed:            NeededSet{"//host": true},
			names:             []string{"//host"},
			nameSet:           map[string]bool{"//host": true},
			packageFacts:      map[string]PackageFacts{"//host": {Host: true}},
			packageToolchains: map[string]*toolchain.Toolchain{"//host": healthy},
			effective:         nil,
		}
		insp.packageToolchains["//host"] = nil
		pkg := insp.readinessPackage("//host", runtime.GOOS, "")
		if pkg.IfCompilerRequired == nil || pkg.IfCompilerRequired.Status != "indeterminate" || pkg.IfCompilerRequired.Reason == "" {
			t.Fatalf("dynamic conditional = %+v", pkg.IfCompilerRequired)
		}
		if pkg.Demand.Kind != "indeterminate" || pkg.Status != "indeterminate" || len(pkg.Tools) != 0 {
			t.Fatalf("dynamic primary = %+v", pkg)
		}
	})
}

func TestReadinessHostTargetGraphGates(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	missingLD := registerPipelineToolchain(t, "rt-gate-missing-ld", toolchain.Tools{CC: exe, CXX: exe, AR: exe})
	missingObjcopy := filepath.Join(t.TempDir(), "absent-objcopy")
	missingOptional := registerPipelineToolchain(t, "rt-gate-missing-objcopy", toolchain.Tools{
		CC: exe, CXX: exe, AR: exe, LD: exe, OBJCOPY: missingObjcopy,
	})
	binaryTarget := TargetFacts{Target: api.NewTargetRegistry().Target("h").SetKind(api.TargetBinary)}
	voidTarget := TargetFacts{Target: api.NewTargetRegistry().Target("idle").SetKind(api.TargetVoid)}

	makeInspection := func(tcName string, targetsDeclared bool, targets []TargetFacts) *Inspection {
		return &Inspection{
			TcName:            tcName,
			Tc:                mustToolchain(t, tcName),
			defaultToolDemand: build.HostCompilerOptional,
			defaultToolLimit:  build.CompilerTools,
			needed:            NeededSet{"//host": true},
			names:             []string{"//host"},
			nameSet:           map[string]bool{"//host": true},
			packageFacts:      map[string]PackageFacts{"//host": {Host: true}},
			packageToolchains: map[string]*toolchain.Toolchain{"//host": mustToolchain(t, tcName)},
			targetsDeclared:   targetsDeclared,
			packageTargets:    map[string][]TargetFacts{"//host": targets},
		}
	}

	binaryInsp := makeInspection(missingLD, true, []TargetFacts{binaryTarget})
	readiness := (&ProjectInspection{Units: []*UnitInspection{{Name: "default", Inspection: binaryInsp}}}).ToolchainReadiness()
	check := readiness.PreSelection.Checks[0]
	if check.Status != "available" || check.Demand.Kind != "executables" ||
		!slices.Equal(check.Demand.RequiredTools, []string{"CC", "CXX", "AR"}) || len(check.Tools) != 3 {
		t.Fatalf("binary host default ResolveTools gate = %+v", check)
	}
	unit := readiness.Units[0]
	pkg := readinessPackageNamedForTest(t, unit, "//host")
	if unit.Status != "missing" || pkg.Status != "missing" || !strings.Contains(pkg.Reason, "ld is not configured") {
		t.Fatalf("binary host package gate = %+v / %+v", unit, pkg)
	}

	voidInsp := makeInspection(missingLD, true, []TargetFacts{voidTarget})
	readiness = (&ProjectInspection{Units: []*UnitInspection{{Name: "default", Inspection: voidInsp}}}).ToolchainReadiness()
	check = readiness.PreSelection.Checks[0]
	if check.Status != "available" || check.Demand.Kind != "definition" || len(check.Tools) != 0 {
		t.Fatalf("void host default loadable gate = %+v", check)
	}
	unit = readiness.Units[0]
	pkg = readinessPackageNamedForTest(t, unit, "//host")
	if unit.Status != "available" || pkg.Status != "available" || pkg.Demand.Kind != "definition" {
		t.Fatalf("void host loadable package = %+v / %+v", unit, pkg)
	}

	optionalInsp := makeInspection(missingOptional, true, []TargetFacts{binaryTarget})
	readiness = (&ProjectInspection{Units: []*UnitInspection{{Name: "default", Inspection: optionalInsp}}}).ToolchainReadiness()
	check = readiness.PreSelection.Checks[0]
	if check.Status != "missing" || !strings.Contains(check.Reason, "OBJCOPY") ||
		!slices.Contains(check.Demand.RequiredTools, "OBJCOPY") || slices.Contains(check.Demand.RequiredTools, "LD") {
		t.Fatalf("binary host missing optional = %+v", check)
	}
	objcopy := readinessToolNamedForTest(t, check.Tools, "OBJCOPY")
	if objcopy.State != "missing" || objcopy.Program != missingObjcopy {
		t.Fatalf("missing optional tool = %+v", objcopy)
	}

	noTargetsInsp := makeInspection(missingLD, false, nil)
	readiness = (&ProjectInspection{Units: []*UnitInspection{{Name: "default", Inspection: noTargetsInsp}}}).ToolchainReadiness()
	check = readiness.PreSelection.Checks[0]
	if check.Status != "indeterminate" || check.Demand.Kind != "indeterminate" || !strings.Contains(check.Reason, "--no-targets") {
		t.Fatalf("no-targets host default = %+v", check)
	}
	unit = readiness.Units[0]
	pkg = readinessPackageNamedForTest(t, unit, "//host")
	if unit.Status != "indeterminate" || pkg.Status != "indeterminate" || pkg.IfCompilerRequired == nil {
		t.Fatalf("no-targets host package = %+v / %+v", unit, pkg)
	}
}

func readinessPackageNamedForTest(t *testing.T, unit ReadinessUnit, name string) ReadinessPackage {
	t.Helper()
	for _, pkg := range unit.Packages {
		if pkg.Name == name {
			return pkg
		}
	}
	t.Fatalf("package %q missing from unit %+v", name, unit)
	return ReadinessPackage{}
}

func readinessToolNamedForTest(t *testing.T, tools []ReadinessTool, name string) ReadinessTool {
	t.Helper()
	for _, tool := range tools {
		if tool.Name == name {
			return tool
		}
	}
	t.Fatalf("tool %q missing from %+v", name, tools)
	return ReadinessTool{}
}
