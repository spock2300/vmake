package api

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/spock2300/vmake/pkg/externalplan"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type BindGlobalFlags struct {
	CFlags   []string
	CxxFlags []string
	LdFlags  []string
	Links    []string
}

func (f BindGlobalFlags) ToArray() [4][]string {
	return [4][]string{f.CFlags, f.CxxFlags, f.LdFlags, f.Links}
}

func recoverScriptError(pkgName string, errp *error) {
	if r := recover(); r != nil {
		*errp = normalizeScriptPanic(pkgName, r)
	}
}

type BindScriptModule struct {
	ContainerID string
	Dir         string
}

type BindPackageCapabilities struct {
	Name                         string
	Repo                         string
	HasBuild                     bool
	HasClean                     bool
	HasConfigureDeps             bool
	HasRequires                  bool
	HasSourceRequires            bool
	HasConditionalSourceRequires bool
	ScriptDigest                 string
}

func BindPackageSnapshot(pkg *Package) *Package {
	snapshot := *pkg
	snapshot.requires.declarations = slices.Clone(pkg.requires.declarations)
	snapshot.sourceRequires.declarations = slices.Clone(pkg.sourceRequires.declarations)
	snapshot.gitURLs = slices.Clone(pkg.gitURLs)
	snapshot.versions = maps.Clone(pkg.versions)
	snapshot.patches = slices.Clone(pkg.patches)
	snapshot.configFuncs = slices.Clone(pkg.configFuncs)
	snapshot.configureDepsFuncs = slices.Clone(pkg.configureDepsFuncs)
	snapshot.buildFuncs = slices.Clone(pkg.buildFuncs)
	snapshot.cleanFuncs = slices.Clone(pkg.cleanFuncs)
	return &snapshot
}

func BindInitScriptPackage(
	host *Package,
	name string,
	scriptDir string,
	digest string,
	modules map[string]BindScriptModule,
	mainFn func(*Package),
) (err error) {
	if host == nil {
		return nil
	}
	pkg := BindPackageSnapshot(host)
	if name != "" {
		pkg.setName(name)
	}
	if scriptDir != "" {
		pkg.setScriptDir(scriptDir)
	}
	if digest != "" {
		pkg.scriptDigest = digest
	}
	if len(modules) > 0 {
		bound := make(map[string]scriptModuleBinding, len(modules))
		for modPath, info := range modules {
			if modPath == "" {
				continue
			}
			bound[modPath] = scriptModuleBinding{
				containerID: info.ContainerID,
				dir:         info.Dir,
			}
		}
		pkg.scriptModules = bound
	}
	pkgName := pkg.fullName()
	if name != "" {
		pkgName = name
	}
	defer recoverScriptError(pkgName, &err)
	if mainFn != nil {
		runScriptInDir(pkgName, scriptDir, pkg.scriptScope, func() { mainFn(pkg) })
	}
	pkg.requires.sealed = true
	pkg.sourceRequires.sealed = true
	*host = *BindPackageSnapshot(pkg)
	return nil
}

func BindPackageInfo(pkg *Package) BindPackageCapabilities {
	if pkg == nil {
		return BindPackageCapabilities{}
	}
	return BindPackageCapabilities{
		Name:              pkg.name,
		Repo:              pkg.repo,
		HasBuild:          len(pkg.buildFuncs) > 0,
		HasClean:          len(pkg.cleanFuncs) > 0,
		HasConfigureDeps:  len(pkg.configureDepsFuncs) > 0,
		HasRequires:       len(pkg.requires.declarations) > 0,
		HasSourceRequires: len(pkg.sourceRequires.declarations) > 0,
		HasConditionalSourceRequires: slices.ContainsFunc(pkg.sourceRequires.declarations, func(d requirement) bool {
			return d.condition.op != ""
		}),
		ScriptDigest: pkg.scriptDigest,
	}
}

func BindNewTestPackage(name, scriptDir string) *Package {
	p := NewPackage()
	p.name = name
	p.scriptDir = scriptDir
	return p
}

func BindNewPackageRef(repo, name string) *Package {
	p := NewPackage()
	p.repo = repo
	p.name = name
	return p
}

func BindSetPackageIdentity(p *Package, repo, name, scriptDir string) *Package {
	if p == nil {
		return nil
	}
	if repo != "" {
		p.repo = repo
	}
	if name != "" {
		p.name = name
	}
	if scriptDir != "" {
		p.scriptDir = scriptDir
	}
	return p
}

func BindSetPackageVersions(p *Package, versions map[string]string) *Package {
	if p != nil {
		p.setVersions(versions)
	}
	return p
}

func BindSetPackagePatches(p *Package, patches []string) *Package {
	if p != nil {
		p.setPatches(patches...)
	}
	return p
}

func BindPackageFullName(p *Package) string { return p.fullName() }

func BindPackageDescription(p *Package) string {
	if p == nil {
		return ""
	}
	return p.description
}

func BindPackageHomepage(p *Package) string {
	if p == nil {
		return ""
	}
	return p.homepage
}

func BindPackageLicense(p *Package) string {
	if p == nil {
		return ""
	}
	return p.license
}

func BindPackageGitURLs(p *Package) []string {
	if p == nil {
		return nil
	}
	return p.gitURLs
}

func BindPackageSubmodules(p *Package) bool {
	if p == nil {
		return false
	}
	return p.submodules
}

func BindPackageVersions(p *Package) map[string]string {
	if p == nil {
		return nil
	}
	return p.versions
}

func BindPackageVersionNames(p *Package) []string {
	if p == nil {
		return nil
	}
	return p.getVersions()
}

func BindPackageGetRef(p *Package, version string) string {
	if p == nil {
		return ""
	}
	return p.getRef(version)
}

func BindPackageSelectVersion(p *Package, constraint string) (string, error) {
	if p == nil {
		return "", fmt.Errorf("package is nil")
	}
	return p.selectVersion(constraint)
}

func BindPackageSelectVersionMulti(p *Package, constraints []string) (string, error) {
	if p == nil {
		return "", fmt.Errorf("package is nil")
	}
	return p.selectVersionMulti(constraints)
}

func BindPackageRequiresObject(p *Package) *Requires {
	if p == nil {
		return nil
	}
	return p.getRequires()
}

func BindPackageSourceRequiresObject(p *Package) *Requires {
	if p == nil {
		return nil
	}
	return p.getSourceRequires()
}

func BindPackageRequires(p *Package) []string {
	if p == nil {
		return nil
	}
	infos := p.requires.Get()
	out := make([]string, 0, len(infos))
	for _, info := range infos {
		out = append(out, info.Name)
	}
	return out
}

type BindConfigResult struct {
	Options                 map[string]*Option
	RejectRules             []BindRejectRule
	UnitRequires            []BindUnitRequire
	FlagRules               []BindGlobalFlagRule
	VisibilityRules         []BindVisibilityRule
	KConfigs                []*KConfigEntry
	Flags                   BindGlobalFlags
	ChipProfile             ChipProfile
	HasChipProfile          bool
	HostPackage             bool
	CompilerIndependent     bool
	DefaultVisibilityHidden bool
}

func bindConfigGlobalFlags(cfgCtx *ConfigContext, dst *BindGlobalFlags) {
	cfgCtx.setGlobalCFlagsFunc(func(f ...string) { dst.CFlags = append(dst.CFlags, f...) })
	cfgCtx.setGlobalCxxFlagsFunc(func(f ...string) { dst.CxxFlags = append(dst.CxxFlags, f...) })
	cfgCtx.setGlobalLdFlagsFunc(func(f ...string) { dst.LdFlags = append(dst.LdFlags, f...) })
	cfgCtx.setGlobalLinksFunc(func(l ...string) { dst.Links = append(dst.Links, l...) })
}

func resolvePhaseWorkDir(workDir string, facts BindPhaseFacts) string {
	if facts.Package != nil {
		if dir := facts.Package.RecipeDir(); dir != "" {
			return dir
		}
	}
	if facts.Dirs.SourceDir != "" {
		return facts.Dirs.SourceDir
	}
	return workDir
}

func BindScriptDirScope(pkg *Package, scope func(string, func())) {
	if pkg != nil {
		pkg.scriptScope = scope
	}
}

func BindScriptReadOnly(pkg *Package, readOnly bool) {
	if pkg != nil {
		pkg.scriptReadOnly = readOnly
	}
}

func BindEvalConfig(pkg *Package, name, recipeDir string) (res BindConfigResult, err error) {
	return BindEvalConfigIn(pkg, name, recipeDir, nil)
}

func BindEvalConfigIn(pkg *Package, name, recipeDir string, mgr *toolchain.Manager) (res BindConfigResult, err error) {
	if pkg == nil {
		return BindConfigResult{}, nil
	}
	if name == "" {
		name = pkg.fullName()
	}
	if recipeDir == "" {
		recipeDir = pkg.RecipeDir()
	}
	defer recoverScriptError(name, &err)

	cfgCtx := NewConfigContextWithPackage(name, pkg)
	cfgCtx.toolchains = mgr
	cfgCtx.recipeDir = recipeDir
	cfgCtx.compilerIndependent = &res.CompilerIndependent
	defer func() { cfgCtx.compilerIndependent = nil }()
	bindConfigGlobalFlags(cfgCtx, &res.Flags)

	execFuncs(pkg.name, recipeDir, pkg.scriptScope, pkg.configFuncs, func(fn ConfigFunc) {
		fn(cfgCtx)
	})

	opts := BindCloneOptions(cfgCtx.options)
	for _, opt := range opts {
		opt.recipeDir = recipeDir
		if valErr := ValidateOption(opt); valErr != nil {
			return BindConfigResult{}, fmt.Errorf("package %s: %w", name, valErr)
		}
	}
	res.Options = opts
	res.RejectRules = BindCloneRejectRules(cfgCtx.rejectRules)
	res.UnitRequires = BindCloneUnitRequires(cfgCtx.unitRequires)
	res.FlagRules = BindCloneGlobalFlagRules(cfgCtx.flagRules)
	res.VisibilityRules = BindCloneVisibilityRules(cfgCtx.visibilityRules)
	res.KConfigs = BindCloneKConfigs(cfgCtx.kconfigEntries)
	for _, entry := range res.KConfigs {
		if entry != nil {
			entry.scriptScope = pkg.scriptScope
		}
	}
	res.ChipProfile = cfgCtx.chipProfile
	res.HasChipProfile = cfgCtx.chipProfileSet && cfgCtx.chipProfile.Name != ""
	res.HostPackage = cfgCtx.hostPackage
	res.DefaultVisibilityHidden = cfgCtx.defaultVisibilityHidden
	return res, nil
}

func BindConfigOptions(ctx *ConfigContext) map[string]*Option {
	if ctx == nil {
		return nil
	}
	return BindCloneOptions(ctx.options)
}

func BindMarkGlobalOption(o *Option) *Option {
	if o != nil {
		o.isGlobal = true
	}
	return o
}

func BindOptionExportDefineSet(o *Option) bool {
	if o == nil {
		return false
	}
	return o.exportDefineIsSet()
}

func BindOptionMacroDefines(o *Option, val any) ([]string, error) {
	return o.macroDefines(val)
}

type BindConfigureDepsInput struct {
	Facts           BindPhaseFacts
	RecipeDir       string
	Options         map[string]*Option
	Values          map[string]any
	Lookup          func(pkg, name string) (any, *Option, error)
	CanonicalizeDep func(dep string) string
	OptionExists    func(depPkg, option string) (bool, error)
	OptionExplicit  func(depPkg, option string) (bool, error)
	RequireUnit     func(unit string) error
}

func preparePhaseState(in BindPhaseFacts, phase BindPhase) (BindPhaseFacts, BindPhaseState, error) {
	facts := bindPhaseFactsName(in)
	state, err := facts.stateFor(phase)
	if err == nil && facts.Package != nil && facts.Package.scriptReadOnly {
		state.readOnlyScripts = true
	}
	return facts, state, err
}

func BindDepConfigDefaults(ctx *DepConfigContext) []DepOptionDefault {
	if ctx == nil {
		return nil
	}
	return ctx.defaultsList()
}

func BindEvalConfigureDeps(in BindConfigureDepsInput) (defs []DepOptionDefault, err error) {
	facts, state, err := preparePhaseState(in.Facts, BindPhaseConfigureDeps)
	if err != nil {
		return nil, err
	}
	if len(facts.Package.configureDepsFuncs) == 0 {
		return nil, nil
	}
	name := facts.Name
	recipeDir := in.RecipeDir
	if recipeDir == "" {
		recipeDir = facts.Package.RecipeDir()
	}
	defer recoverScriptError(name, &err)

	depCtx := NewDepConfigContext(name, facts.Dirs.SourceDir, maps.Clone(in.Values), BindCloneOptions(in.Options))
	depCtx.env.BindPhaseState = state
	depCtx.setPackage(facts.Package)
	depCtx.optionExists = in.OptionExists
	depCtx.optionExplicit = in.OptionExplicit
	depCtx.requireUnit = in.RequireUnit
	if in.Lookup != nil {
		canon := in.CanonicalizeDep
		if canon == nil {
			canon = func(dep string) string { return CanonicalizePackageRef(LocalContainerID, dep) }
		}
		depCtx.setConfigLookup(func(pkg, optName string) (any, *Option, error) {
			val, opt, lookupErr := in.Lookup(pkg, optName)
			if lookupErr != nil || opt == nil {
				return val, opt, lookupErr
			}
			if in.OptionExists != nil {
				ok, existsErr := in.OptionExists(pkg, optName)
				if existsErr != nil || !ok {
					return val, opt, lookupErr
				}
			}
			if in.OptionExplicit != nil {
				explicit, expErr := in.OptionExplicit(pkg, optName)
				if expErr != nil || explicit {
					return val, opt, nil
				}
			}
			targetPkg := canon(pkg)
			for i := len(depCtx.defaults) - 1; i >= 0; i-- {
				d := depCtx.defaults[i]
				if strings.HasPrefix(d.Dep, "@") || d.Option != optName {
					continue
				}
				if canon(d.Dep) == targetPkg {
					normVal := NormalizeOptionValue(opt, d.Value)
					if err := ValidateOptionValue(opt, normVal); err != nil {
						return nil, nil, err
					}
					return normVal, opt, nil
				}
			}
			return val, opt, nil
		})
	}
	execFuncs(facts.Package.name, recipeDir, facts.Package.scriptScope, facts.Package.configureDepsFuncs, func(fn ConfigureDepsFunc) {
		fn(depCtx)
	})
	return depCtx.defaultsList(), nil
}

type BindBuildCallbacks struct {
	Lookup             func(pkg, name string) (any, *Option, error)
	DepSourceDir       func(depRef string) string
	LookupDepSourceDir func(depRef string) (string, bool)
	TargetOutput       func(ctx *BuildContext, caller *Target, ref, outputName string) (string, error)
	TargetMeta         func(ctx *BuildContext, ref, key string) (any, bool, error)
}

type BindBuildInput struct {
	DraftCheck     bool
	WorkDir        string
	Facts          BindPhaseFacts
	Options        map[string]*Option
	VisibleGlobals map[string]*Option
	Values         map[string]any
	GlobalValues   map[string]any
	KConfigs       map[string]*KConfigResult
	Callbacks      BindBuildCallbacks
}

type BindBuildResult struct {
	Ctx            *BuildContext
	Targets        map[string]*Target
	Warnings       []string
	ImportConfigs  []string
	HasGenerators  bool
	GeneratedFiles []string
}

func bindAccessOptions(acc *configReader, env *runtimeEnv, options, visibleGlobals map[string]*Option, globalValues map[string]any) {
	if options != nil {
		acc.setOptions(BindCloneOptions(options))
	}
	if len(visibleGlobals) > 0 || len(globalValues) > 0 {
		acc.mergeGlobals(BindCloneOptions(visibleGlobals), globalValues)
	}
	env.cfgVals = acc.cfgVals
}

func BindSetBuildContextOptions(ctx *BuildContext, options map[string]*Option) *BuildContext {
	if ctx != nil {
		ctx.setOptions(options)
	}
	return ctx
}

func BindSetBuildContextValues(ctx *BuildContext, vals map[string]any) *BuildContext {
	if ctx != nil {
		ctx.cfgVals = vals
		ctx.env.cfgVals = vals
	}
	return ctx
}

func BindMergeBuildContextGlobals(ctx *BuildContext, globalOptions map[string]*Option, globalVals map[string]any) {
	if ctx != nil {
		ctx.mergeGlobals(globalOptions, globalVals)
		ctx.env.cfgVals = ctx.cfgVals
	}
}

func BindSetDepConfigValues(ctx *DepConfigContext, vals map[string]any) *DepConfigContext {
	if ctx != nil {
		ctx.cfgVals = vals
	}
	return ctx
}

func BindSetCleanContextOptions(ctx *CleanContext, options map[string]*Option) *CleanContext {
	if ctx != nil {
		ctx.setOptions(options)
	}
	return ctx
}

func BindEvalBuild(in BindBuildInput) (res BindBuildResult, err error) {
	facts, state, err := preparePhaseState(in.Facts, BindPhaseBuild)
	if err != nil {
		return BindBuildResult{}, err
	}
	name := facts.Name
	defer recoverScriptError(name, &err)

	buildCtx := NewBuildContext(name, maps.Clone(in.Values))
	buildCtx.env.BindPhaseState = state
	buildCtx.env.draftCheck = in.DraftCheck
	buildCtx.setPackage(facts.Package)
	bindAccessOptions(&buildCtx.configReader, &buildCtx.env, in.Options, in.VisibleGlobals, in.GlobalValues)
	if facts.Toolchain != nil {
		flags := DefaultBuildFlags(facts.Toolchain.Name, facts.Platform.OSOrHost())
		buildCtx.SetDefaultFlags(flags.CFlags, flags.CxxFlags, flags.LdFlags)
	}
	maps.Copy(buildCtx.kconfigs, in.KConfigs)

	cb := in.Callbacks
	if cb.Lookup != nil {
		buildCtx.setConfigLookup(cb.Lookup)
	}
	if cb.DepSourceDir != nil {
		buildCtx.depSourceDirFunc = cb.DepSourceDir
	}
	if cb.LookupDepSourceDir != nil {
		buildCtx.lookupDepSourceDirFunc = cb.LookupDepSourceDir
	}
	if cb.TargetOutput != nil {
		buildCtx.setTargetOutputResolver(func(caller *Target, ref, outputName string) (string, error) {
			return cb.TargetOutput(buildCtx, caller, ref, outputName)
		})
	}
	if cb.TargetMeta != nil {
		buildCtx.setTargetMetaResolver(func(ref, key string) (any, bool, error) {
			return cb.TargetMeta(buildCtx, ref, key)
		})
	}

	if facts.Package != nil {
		workDir := resolvePhaseWorkDir(in.WorkDir, facts)
		execFuncs(facts.Package.name, workDir, facts.Package.scriptScope, facts.Package.buildFuncs, func(fn BuildFunc) {
			buildCtx.env.declaringBuild = true
			defer func() { buildCtx.env.declaringBuild = false }()
			fn(buildCtx)
		})
	}

	buildCtx.validateOutputBindings()
	targets := make(map[string]*Target, len(buildCtx.getTargets()))
	for targetName, target := range buildCtx.getTargets() {
		if !target.IsTest() {
			switch {
			case target.skipReasonStr() != "":
				fatalScript(name, "SetSkip", "target %q: SetSkip requires SetTest(true)", targetName)
			case target.isTestSerialFlag():
				fatalScript(name, "SetTestSerial", "target %q: SetTestSerial requires SetTest(true)", targetName)
			case target.testTimeoutSec() > 0:
				fatalScript(name, "SetTestTimeout", "target %q: SetTestTimeout requires SetTest(true)", targetName)
			}
		} else if target.Kind() != TargetBinary {
			switch {
			case target.skipReasonStr() != "" && target.Kind() != TargetVoid:
				fatalScript(name, "SetSkip", "target %q: SetSkip requires SetKind(api.TargetBinary) or SetKind(api.TargetVoid), got %q", targetName, target.Kind())
			case target.isTestSerialFlag():
				fatalScript(name, "SetTestSerial", "target %q: SetTestSerial requires SetKind(api.TargetBinary), got %q", targetName, target.Kind())
			case target.testTimeoutSec() > 0:
				fatalScript(name, "SetTestTimeout", "target %q: SetTestTimeout requires SetKind(api.TargetBinary), got %q", targetName, target.Kind())
			}
		}
		if facts.CompilerIndependent {
			switch {
			case target.Kind() != TargetVoid:
				fatalScript(name, "OnBuild", "compiler-independent target %q must be void, got %s", targetName, target.Kind())
			case len(target.Files()) != 0:
				fatalScript(name, "OnBuild", "compiler-independent target %q cannot compile source files", targetName)
			case len(target.postLinkSteps()) != 0:
				fatalScript(name, "OnBuild", "compiler-independent target %q cannot request post-link tool %q", targetName, target.postLinkSteps()[0].Tool)
			}
		}
		targets[targetName] = SnapshotTarget(target)
	}
	buildCtx.freeze()
	res = BindBuildResult{
		Ctx:            buildCtx,
		Targets:        targets,
		Warnings:       append([]string(nil), buildCtx.warnings...),
		ImportConfigs:  append([]string(nil), buildCtx.importConfigs...),
		HasGenerators:  len(buildCtx.generators) > 0,
		GeneratedFiles: buildCtx.hostGeneratedFiles(),
	}
	return res, nil
}

type BindLifecycleInput struct {
	WorkDir        string
	Facts          BindPhaseFacts
	Options        map[string]*Option
	VisibleGlobals map[string]*Option
	Values         map[string]any
	GlobalValues   map[string]any
}

func bindLifecycleBase(acc *configReader, env *runtimeEnv, in BindLifecycleInput) string {
	bindAccessOptions(acc, env, in.Options, in.VisibleGlobals, in.GlobalValues)
	return resolvePhaseWorkDir(in.WorkDir, in.Facts)
}

func BindEvalClean(in BindLifecycleInput) (err error) {
	facts, state, err := preparePhaseState(in.Facts, BindPhaseClean)
	if err != nil {
		return err
	}
	if len(facts.Package.cleanFuncs) == 0 {
		return nil
	}
	name := facts.Name
	defer recoverScriptError(name, &err)

	cleanCtx := NewCleanContext(name, maps.Clone(in.Values))
	cleanCtx.env.BindPhaseState = state
	cleanCtx.setPackage(facts.Package)
	workDir := bindLifecycleBase(&cleanCtx.configReader, &cleanCtx.env, in)
	execFuncs(facts.Package.name, workDir, facts.Package.scriptScope, facts.Package.cleanFuncs, func(fn CleanFunc) {
		fn(cleanCtx)
	})
	return nil
}

func BindBuildContextToolchain(ctx *BuildContext) *toolchain.Toolchain {
	if ctx == nil {
		return nil
	}
	return ctx.env.tc
}

func BindBuildContextHasGenerators(ctx *BuildContext) bool {
	if ctx == nil {
		return false
	}
	return len(ctx.generators) > 0
}

func BindBuildContextGeneratedFiles(ctx *BuildContext) []string {
	if ctx == nil {
		return nil
	}
	var files []string
	for _, g := range ctx.generators {
		if g.relPath != "" {
			files = append(files, g.relPath)
		}
	}
	return files
}

func BindBuildContextRunGenerators(ctx *BuildContext, sourceDir, buildDir string, onWrite func(string)) error {
	if ctx == nil {
		return nil
	}
	return ctx.hostRunGenerators(sourceDir, buildDir, onWrite)
}

func BindBuildContextWarnings(ctx *BuildContext) []string {
	if ctx == nil || len(ctx.warnings) == 0 {
		return nil
	}
	return append([]string(nil), ctx.warnings...)
}

func BindBuildContextSyncFlags(ctx *BuildContext, flags [4][]string) {
	if ctx == nil {
		return
	}
	ctx.env.globalCFlags = flags[0]
	ctx.env.globalCxxFlags = flags[1]
	ctx.env.globalLdFlags = flags[2]
	ctx.env.globalLinks = flags[3]
}

func BindBuildContextExecutedHelperStages(ctx *BuildContext) int {
	if ctx == nil {
		return 0
	}
	return ctx.env.helperStageCount()
}

func BindBuildContextDirs(ctx *BuildContext) PkgDirs {
	if ctx == nil {
		return PkgDirs{}
	}
	return ctx.env.dirs
}

func BindBuildContextTargets(ctx *BuildContext) map[string]*Target {
	if ctx == nil || ctx.targetRegistry == nil {
		return nil
	}
	return maps.Clone(ctx.targetRegistry.targets)
}

func BindBuildContextInstallItems(ctx *BuildContext) []InstallItem {
	if ctx == nil || ctx.installItemHolder == nil {
		return nil
	}
	return append([]InstallItem(nil), ctx.installItemHolder.items...)
}

func BindBuildContextInstallFilter(ctx *BuildContext) func(path string, isTargetOutput bool) bool {
	if ctx == nil || ctx.installItemHolder == nil {
		return nil
	}
	return ctx.installItemHolder.filter
}

func BindBuildContextGenConfigHeader(ctx *BuildContext) bool {
	return ctx != nil && ctx.genConfigHeader
}

func BindBuildContextGenConfigDefines(ctx *BuildContext) bool {
	return ctx != nil && ctx.genConfigDefines
}

func BindBuildContextImportConfigs(ctx *BuildContext) []string {
	if ctx == nil || len(ctx.importConfigs) == 0 {
		return nil
	}
	return append([]string(nil), ctx.importConfigs...)
}

func BindAddBuildContextDefines(ctx *BuildContext, defines []string) {
	if ctx == nil || len(defines) == 0 {
		return
	}
	for _, t := range ctx.getTargets() {
		for _, d := range defines {
			if d != "" {
				t.defines = append(t.defines, d)
			}
		}
	}
}

func BindBuildContextConfig(ctx *BuildContext) (map[string]*Option, map[string]any) {
	if ctx == nil {
		return nil, nil
	}
	return ctx.options, ctx.cfgVals
}

func BindSetBuildContextImports(ctx *BuildContext, resolvedImports []string) {
	if ctx == nil {
		return
	}
	ctx.importConfigs = resolvedImports
}

func BindBuildContextSetKConfigResult(ctx *BuildContext, name string, result *KConfigResult) {
	if ctx == nil {
		return
	}
	if ctx.kconfigs == nil {
		ctx.kconfigs = make(map[string]*KConfigResult)
	}
	ctx.kconfigs[name] = result
}

func BindVisibilityFlags(hidden bool) (cflags, cxxflags []string) {
	if !hidden {
		return nil, nil
	}
	return []string{"-fvisibility=hidden"}, []string{"-fvisibility=hidden", "-fvisibility-inlines-hidden"}
}

func BindSelectTargetOutput(t *Target, name string) (path string, postLink bool, err error) {
	if name != "" {
		out, ok := t.namedOutputs[name]
		if !ok {
			return "", false, BindNamedOutputNotFoundError(t.name, name)
		}
		return out, t.kind != TargetVoid || strings.Contains(out, "{output}"), nil
	}
	if t.kind != TargetVoid {
		return "", false, nil
	}
	outs := t.Outputs()
	switch len(outs) {
	case 0:
		return "", false, BindNamedOutputNotFoundError(t.name, "")
	case 1:
		return outs[0], false, nil
	default:
		return "", false, fmt.Errorf("TargetVoid %q declares %d outputs; pass an explicit output name", t.name, len(outs))
	}
}

type outputBinding struct {
	consumer, producer, name, path string
	resolve                        func(*Target) (string, error)
}

func BindRecordTargetOutput(ctx *BuildContext, caller, producer *Target, name, path string, resolve func(*Target) (string, error)) {
	if caller == nil || !ctx.env.declaringBuild {
		return
	}
	ctx.outputBindings = append(ctx.outputBindings, outputBinding{consumer: caller.name, producer: producer.name, name: name, path: path, resolve: resolve})
}

func (ctx *BuildContext) validateOutputBindings() {
	for _, binding := range ctx.outputBindings {
		if t := ctx.getTargets()[binding.producer]; t != nil {
			if path, err := binding.resolve(t); err == nil && path == binding.path {
				continue
			}
		}
		fatalScript(ctx.PackageName(), "OnBuild", "target %q: binding to %q output %q is no longer valid; finalize outputs before consuming them", binding.consumer, binding.producer, binding.name)
	}
	ctx.outputBindings = nil
}

type namedOutputNotFoundError struct {
	msg string
}

func (e namedOutputNotFoundError) Error() string { return e.msg }

func BindNamedOutputNotFoundError(targetName, outputName string) error {
	if outputName == "" {
		return fmt.Errorf("TargetVoid %q declares no outputs; call AddOutputs/AddNamedOutput or pass a named output", targetName)
	}
	return namedOutputNotFoundError{msg: fmt.Sprintf("target %q has no named output %q", targetName, outputName)}
}

func BindIsNamedOutputNotFound(err error) bool {
	_, ok := err.(namedOutputNotFoundError)
	return ok
}

type BindTargetInstallMode uint8

const (
	BindTargetInstallUnset BindTargetInstallMode = iota
	BindTargetInstallEnabled
	BindTargetInstallDisabled
)

func BindTargetUnitDeps(t *Target) []CrossUnitOutputEdge {
	if t == nil || len(t.unitDeps) == 0 {
		return nil
	}
	return append([]CrossUnitOutputEdge(nil), t.unitDeps...)
}

func BindTargetExternalActions(t *Target) []externalplan.Action {
	if t == nil || len(t.externalActions) == 0 {
		return nil
	}
	return cloneExternalActions(t.externalActions)
}

func BindTargetInstallState(t *Target) BindTargetInstallMode {
	if t == nil {
		return BindTargetInstallUnset
	}
	return t.installState
}

func BindTargetHasExplicitInputs(t *Target) bool {
	return t != nil && len(t.inputs) > 0
}

func BindTargetConsumedOutputs(t *Target) []string {
	if t == nil || len(t.consumedOutputs) == 0 {
		return nil
	}
	return append([]string(nil), t.consumedOutputs...)
}

func BindTargetBuildFunc(t *Target) ActionFunc {
	if t == nil {
		return nil
	}
	return t.getBuildFunc()
}

func BindTargetPostLinkSteps(t *Target) []PostLinkStep {
	if t == nil {
		return nil
	}
	return t.postLinkSteps()
}

func BindTargetPostLinkDeps(t *Target) []string {
	if t == nil {
		return nil
	}
	return t.getPostLinkDeps()
}

func BindTargetPostLinkOutputs(t *Target) []string {
	if t == nil {
		return nil
	}
	return t.postLinkOutputs()
}

func BindBuildContextHasExplicitStagingDir(ctx *BuildContext) bool {
	return ctx != nil && ctx.env.stagingDir != ""
}

func BindReadTypedOptionValue(values map[string]any, defs map[string]*Option, typ OptionType, name string) any {
	reader := newConfigReader(values, defs)
	switch typ {
	case OptionBool:
		return reader.Bool(name)
	case OptionInt:
		return reader.Int(name)
	default:
		return reader.String(name)
	}
}

func BindTargetGenRules(t *Target) []GenRule {
	if t == nil {
		return nil
	}
	return t.getGenRules()
}

func BindTargetActionInputs(t *Target) map[string]any {
	if t == nil {
		return nil
	}
	return t.cloneActionInputs()
}

func BindTargetIncludeRule(t *Target, dir string) []string {
	if t == nil {
		return nil
	}
	return t.includeRule(dir)
}

func BindTargetExcludedFiles(t *Target) []string {
	if t == nil {
		return nil
	}
	return t.excludedFiles()
}

func BindTargetNoInstall(t *Target) bool {
	if t == nil {
		return true
	}
	return t.noInstall()
}

func BindTargetSkipReason(t *Target) string {
	if t == nil {
		return ""
	}
	return t.skipReasonStr()
}

func BindTargetIsTestSerial(t *Target) bool {
	return t != nil && t.isTestSerialFlag()
}

func BindTargetTestTimeout(t *Target) int {
	if t == nil {
		return 0
	}
	return t.testTimeoutSec()
}

func BindTargetUsesRequires(t *Target) bool {
	return t != nil && t.usesRequires()
}

func BindTargetHasDep(t *Target, depRef string) bool {
	return t != nil && t.hasDep(depRef)
}

func BindTargetHasPrivateDep(t *Target, depRef string) bool {
	return t != nil && t.hasPrivateDep(depRef)
}

type BindImportedOptionSet struct {
	Options        map[string]*Option
	Values         map[string]any
	CrossContainer bool
}

func BindMergeImportedOptionSets(localOpts map[string]*Option, localVals map[string]any, sets []BindImportedOptionSet) (map[string]*Option, map[string]any) {
	mergedOpts := make(map[string]*Option, len(localOpts))
	mergedVals := make(map[string]any, len(localVals))
	maps.Copy(mergedOpts, localOpts)
	maps.Copy(mergedVals, localVals)
	for _, dep := range sets {
		for k, opt := range dep.Options {
			if dep.CrossContainer && opt != nil && opt.IsInternal() {
				continue
			}
			if _, exists := mergedOpts[k]; !exists {
				mergedOpts[k] = opt
			}
		}
		for k, val := range dep.Values {
			if dep.CrossContainer {
				if opt := dep.Options[k]; opt != nil && opt.IsInternal() {
					continue
				}
			}
			if _, exists := mergedVals[k]; !exists {
				mergedVals[k] = val
			}
		}
	}
	return mergedOpts, mergedVals
}
