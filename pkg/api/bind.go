package api

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"sync"

	"github.com/spock2300/vmake/pkg/externalplan"
	vlog "github.com/spock2300/vmake/pkg/log"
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
	snapshot.installFuncs = slices.Clone(pkg.installFuncs)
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
		pkg.SetName(name)
	}
	if scriptDir != "" {
		pkg.SetScriptDir(scriptDir)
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
	pkgName := pkg.FullName()
	if name != "" {
		pkgName = name
	}
	defer recoverScriptError(pkgName, &err)
	if mainFn != nil {
		runScriptInDir(pkgName, scriptDir, pkg.scriptScope, func() { mainFn(pkg) })
	}
	if fn := pkg.hostGetPackageFunc(); fn != nil {
		runScriptInDir(pkgName, scriptDir, pkg.scriptScope, func() { fn(pkg) })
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

type BindConfigResult struct {
	Options                 map[string]*Option
	RejectRules             []BindRejectRule
	UnitRequires            []BindUnitRequire
	KConfigs                []*KConfigEntry
	Flags                   BindGlobalFlags
	ChipProfile             ChipProfile
	HasChipProfile          bool
	HostPackage             bool
	CompilerIndependent     bool
	DefaultVisibilityHidden bool
	ProvidedLinkerScript    string
}

func bindConfigGlobalFlags(cfgCtx *ConfigContext, dst *BindGlobalFlags) {
	cfgCtx.setGlobalCFlagsFunc(func(f ...string) { dst.CFlags = append(dst.CFlags, f...) })
	cfgCtx.setGlobalCxxFlagsFunc(func(f ...string) { dst.CxxFlags = append(dst.CxxFlags, f...) })
	cfgCtx.setGlobalLdFlagsFunc(func(f ...string) { dst.LdFlags = append(dst.LdFlags, f...) })
	cfgCtx.setGlobalLinksFunc(func(l ...string) { dst.Links = append(dst.Links, l...) })
}

func resolvePhaseWorkDir(workDir string, facts BindPhaseFacts) string {
	if facts.SrcCodeDir != "" {
		workDir = facts.SrcCodeDir
	}
	if workDir == "" {
		workDir = facts.Dirs.SourceDir
	}
	if facts.Phase == BindPhaseBuild && facts.Dirs.BuildDir == "" && facts.Package != nil {
		if _, err := os.Stat(workDir); os.IsNotExist(err) {
			return facts.Package.RecipeDir()
		}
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

func BindScriptToolAccess(pkgName string) (func(string), ConfigFunc) {
	var mu sync.Mutex
	var independent bool
	var firstUse string
	return func(op string) {
			mu.Lock()
			defer mu.Unlock()
			requireCompilerAccess(pkgName, op, independent)
			if firstUse == "" {
				firstUse = op
			}
		}, func(ctx *ConfigContext) {
			mu.Lock()
			defer mu.Unlock()
			independent = *ctx.compilerIndependent
			if firstUse != "" {
				requireCompilerAccess(pkgName, firstUse, independent)
			}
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
		name = pkg.FullName()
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

	opts := BindCloneOptions(cfgCtx.GetOptions())
	for _, opt := range opts {
		opt.recipeDir = recipeDir
		if valErr := ValidateOption(opt); valErr != nil {
			return BindConfigResult{}, fmt.Errorf("package %s: %w", name, valErr)
		}
	}
	res.Options = opts
	res.RejectRules = BindCloneRejectRules(cfgCtx.rejectRules)
	res.UnitRequires = BindCloneUnitRequires(cfgCtx.unitRequires)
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
	res.ProvidedLinkerScript = cfgCtx.providedLinkerScript
	return res, nil
}

type BindApplyInput struct {
	Package        *Package
	Name           string
	Options        map[string]*Option
	VisibleGlobals map[string]*Option
	Values         map[string]any
	HostPackage    bool
	ChipProfile    ChipProfile
	Toolchains     *toolchain.Manager
}

type BindApplyResult struct {
	Flags                   BindGlobalFlags
	DefaultVisibilityHidden bool
	ProvidedLinkerScript    string
}

func BindEvalApply(in BindApplyInput) (res BindApplyResult, err error) {
	if in.Package == nil || len(in.Options) == 0 {
		return BindApplyResult{}, nil
	}
	name := in.Name
	if name == "" {
		name = in.Package.FullName()
	}
	defer recoverScriptError(name, &err)

	mergedOpts := make(map[string]*Option, len(in.VisibleGlobals)+len(in.Options))
	for k, opt := range in.VisibleGlobals {
		mergedOpts[k] = BindCloneOption(opt)
	}
	for k, opt := range in.Options {
		if opt != nil && opt.IsGlobal() {
			if _, ok := in.VisibleGlobals[k]; ok {
				continue
			}
		}
		mergedOpts[k] = BindCloneOption(opt)
	}

	applyCtx := NewConfigContextWithPackage(name, in.Package)
	applyCtx.toolchains = in.Toolchains
	applyCtx.applyPhase = true
	applyCtx.hostPackage = in.HostPackage
	applyCtx.chipProfile = in.ChipProfile
	applyCtx.chipProfileSet = in.ChipProfile.Name != ""
	applyCtx.ConfigAccessor = newLockedConfigAccessor(name, maps.Clone(in.Values), mergedOpts)
	bindConfigGlobalFlags(applyCtx, &res.Flags)

	for _, optName := range slices.Sorted(maps.Keys(in.Options)) {
		opt := in.Options[optName]
		if opt == nil || opt.OnApply() == nil {
			continue
		}
		val, ok := applyCtx.cfgVals[optName]
		if !ok || val == nil {
			val = opt.Default()
		}
		val = NormalizeOptionValue(opt, val)
		vlog.Debug("  %s/%s = %v", name, optName, val)
		applyCtx.recipeDir = opt.recipeDir
		runScriptInDir(name, applyCtx.RecipeDir(), in.Package.scriptScope, func() { opt.OnApply()(applyCtx, val) })
	}

	res.DefaultVisibilityHidden = applyCtx.defaultVisibilityHidden
	res.ProvidedLinkerScript = applyCtx.providedLinkerScript
	return res, nil
}

type BindConfigureDepsInput struct {
	Facts          BindPhaseFacts
	RecipeDir      string
	Options        map[string]*Option
	Values         map[string]any
	Lookup         func(pkg, name string) (any, *Option, error)
	OptionExists   func(depPkg, option string) (bool, error)
	OptionExplicit func(depPkg, option string) (bool, error)
	RequireUnit    func(unit string) error
}

func preparePhaseState(in BindPhaseFacts, phase BindPhase) (BindPhaseFacts, BindPhaseState, error) {
	facts := bindPhaseFactsName(in)
	state, err := facts.stateFor(phase)
	if err == nil && facts.Package != nil && facts.Package.scriptReadOnly {
		state.readOnlyScripts = true
	}
	return facts, state, err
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
	if in.Lookup != nil {
		depCtx.setConfigLookup(in.Lookup)
	}
	depCtx.optionExists = in.OptionExists
	depCtx.optionExplicit = in.OptionExplicit
	depCtx.requireUnit = in.RequireUnit
	execFuncs(facts.Package.name, recipeDir, facts.Package.scriptScope, facts.Package.configureDepsFuncs, func(fn ConfigureDepsFunc) {
		fn(depCtx)
	})
	return depCtx.Defaults(), nil
}

type BindBuildCallbacks struct {
	Lookup        func(pkg, name string) (any, *Option, error)
	DepOutput     func(ctx *BuildContext, depRef string) string
	DepBuildDir   func(ctx *BuildContext, depRef string) string
	DepSrcDir     func(depRef string) string
	DepPackageDir func(depRef string) string
	TargetOutput  func(ctx *BuildContext, caller *Target, ref, outputName string) (string, error)
	TargetMeta    func(ctx *BuildContext, ref, key string) (any, bool, error)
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
	Ctx                  *BuildContext
	Targets              map[string]*Target
	Warnings             []string
	ProvidedLinkerScript string
	ImportConfigs        []string
	HasGenerators        bool
	GeneratedFiles       []string
}

func bindAccessOptions(acc *ConfigAccessor, env *runtimeEnv, options, visibleGlobals map[string]*Option, globalValues map[string]any) {
	if options != nil {
		acc.SetOptions(BindCloneOptions(options))
	}
	if len(visibleGlobals) > 0 || len(globalValues) > 0 {
		acc.MergeGlobals(BindCloneOptions(visibleGlobals), globalValues)
	}
	env.cfgVals = acc.cfgVals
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
	bindAccessOptions(&buildCtx.ConfigAccessor, &buildCtx.env, in.Options, in.VisibleGlobals, in.GlobalValues)
	if facts.Toolchain != nil {
		flags := DefaultBuildFlags(facts.Toolchain.Name, facts.Platform.OSOrHost())
		buildCtx.SetDefaultFlags(flags.CFlags, flags.CxxFlags, flags.LdFlags)
	}
	maps.Copy(buildCtx.kconfigs, in.KConfigs)

	cb := in.Callbacks
	if cb.Lookup != nil {
		buildCtx.setConfigLookup(cb.Lookup)
	}
	if cb.DepOutput != nil {
		buildCtx.setDepOutputFunc(func(depRef string) string { return cb.DepOutput(buildCtx, depRef) })
	}
	if cb.DepBuildDir != nil {
		buildCtx.depBuildDirFunc = func(depRef string) string { return cb.DepBuildDir(buildCtx, depRef) }
	}
	if cb.DepSrcDir != nil {
		buildCtx.depSrcDirFunc = cb.DepSrcDir
	}
	if cb.DepPackageDir != nil {
		buildCtx.setDepPackageDirFunc(cb.DepPackageDir)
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
	targets := make(map[string]*Target, len(buildCtx.GetTargets()))
	for targetName, target := range buildCtx.GetTargets() {
		if !target.IsTest() {
			switch {
			case target.SkipReason() != "":
				fatalScript(name, "SetSkip", "target %q: SetSkip requires SetTest(true)", targetName)
			case target.IsTestSerial():
				fatalScript(name, "SetTestSerial", "target %q: SetTestSerial requires SetTest(true)", targetName)
			case target.TestTimeout() > 0:
				fatalScript(name, "SetTestTimeout", "target %q: SetTestTimeout requires SetTest(true)", targetName)
			}
		} else if target.Kind() != TargetBinary {
			switch {
			case target.SkipReason() != "":
				fatalScript(name, "SetSkip", "target %q: SetSkip requires SetKind(api.TargetBinary), got %q", targetName, target.Kind())
			case target.IsTestSerial():
				fatalScript(name, "SetTestSerial", "target %q: SetTestSerial requires SetKind(api.TargetBinary), got %q", targetName, target.Kind())
			case target.TestTimeout() > 0:
				fatalScript(name, "SetTestTimeout", "target %q: SetTestTimeout requires SetKind(api.TargetBinary), got %q", targetName, target.Kind())
			}
		}
		if facts.CompilerIndependent {
			switch {
			case target.Kind() != TargetVoid:
				fatalScript(name, "OnBuild", "compiler-independent target %q must be void, got %s", targetName, target.Kind())
			case len(target.Files()) != 0:
				fatalScript(name, "OnBuild", "compiler-independent target %q cannot compile source files", targetName)
			case len(target.PostLinkSteps()) != 0:
				fatalScript(name, "OnBuild", "compiler-independent target %q cannot request post-link tool %q", targetName, target.PostLinkSteps()[0].Tool)
			}
		}
		targets[targetName] = SnapshotTarget(target)
	}
	res = BindBuildResult{
		Ctx:                  buildCtx,
		Targets:              targets,
		Warnings:             append([]string(nil), buildCtx.warnings...),
		ProvidedLinkerScript: buildCtx.providedLinkerScript,
		ImportConfigs:        append([]string(nil), buildCtx.importConfigs...),
		HasGenerators:        len(buildCtx.generators) > 0,
		GeneratedFiles:       buildCtx.hostGeneratedFiles(),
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

type BindInstallResult struct {
	Items     []InstallItem
	Filter    InstallFilterFunc
	Prefix    string
	PrefixSet bool
}

func bindLifecycleBase(acc *ConfigAccessor, env *runtimeEnv, in BindLifecycleInput) string {
	bindAccessOptions(acc, env, in.Options, in.VisibleGlobals, in.GlobalValues)
	return resolvePhaseWorkDir(in.WorkDir, in.Facts)
}

func BindEvalInstall(in BindLifecycleInput) (res BindInstallResult, err error) {
	facts, state, err := preparePhaseState(in.Facts, BindPhaseInstall)
	if err != nil {
		return BindInstallResult{}, err
	}
	name := facts.Name
	defer recoverScriptError(name, &err)

	installCtx := NewInstallContext(name, maps.Clone(in.Values))
	installCtx.env.BindPhaseState = state
	installCtx.setPackage(facts.Package)
	workDir := bindLifecycleBase(&installCtx.ConfigAccessor, &installCtx.env, in)
	execFuncs(facts.Package.name, workDir, facts.Package.scriptScope, facts.Package.installFuncs, func(fn InstallFunc) {
		fn(installCtx)
	})
	return BindInstallResult{
		Items:     installCtx.GetInstallItems(),
		Filter:    installCtx.GetInstallFilter(),
		Prefix:    installCtx.Prefix(),
		PrefixSet: installCtx.PrefixSet(),
	}, nil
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
	workDir := bindLifecycleBase(&cleanCtx.ConfigAccessor, &cleanCtx.env, in)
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

func BindBuildContextProvidedLinkerScript(ctx *BuildContext) string {
	if ctx == nil {
		return ""
	}
	return ctx.providedLinkerScript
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
	return ctx.env.executedHelperStages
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
		return out.path, out.postLink, nil
	}
	if t.kind != TargetVoid {
		return "", false, nil
	}
	switch len(t.outputs) {
	case 0:
		return "", false, BindNamedOutputNotFoundError(t.name, "")
	case 1:
		return t.outputs[0], false, nil
	default:
		return "", false, fmt.Errorf("TargetVoid %q declares %d outputs; pass an explicit output name", t.name, len(t.outputs))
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
		if t := ctx.GetTargets()[binding.producer]; t != nil {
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

type BindKConfig struct {
	Tree       *KConfigTree
	Eval       func(map[string]string) EvalResult
	Render     func(map[string]string) RenderResult
	Load       func(string) LoadResult
	RenderText func(values map[string]string, text string) RenderResult
	state      *kconfigHookState
}

type kconfigHookState struct {
	mu  sync.Mutex
	err error
}

func (s *kconfigHookState) record(err error) {
	if s == nil || err == nil {
		return
	}
	s.mu.Lock()
	if s.err == nil {
		s.err = err
	}
	s.mu.Unlock()
}

func (s *kconfigHookState) get() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

func (b BindKConfig) HookError() error {
	return b.state.get()
}

func BindKConfigHooks(entry *KConfigEntry) BindKConfig {
	if entry == nil {
		return BindKConfig{}
	}
	state := &kconfigHookState{}
	owner := entry.owner
	if owner == "" {
		owner = entry.name
	}
	run := func(fn func()) (err error) {
		defer func() {
			if r := recover(); r != nil {
				err = normalizeScriptPanic(owner, r)
				state.record(err)
			}
		}()
		runScriptInDir(owner, entry.recipeDir, entry.scriptScope, fn)
		return nil
	}
	bindings := BindKConfig{Tree: entry.tree, state: state}
	if fn := entry.evalFn; fn != nil {
		bindings.Eval = func(values map[string]string) EvalResult {
			var res EvalResult
			if err := run(func() { res = fn(values) }); err != nil {
				return EvalResult{Diagnostics: []Diagnostic{{Message: err.Error()}}}
			}
			return res
		}
	}
	if fn := entry.renderFn; fn != nil {
		bindings.Render = func(values map[string]string) RenderResult {
			var res RenderResult
			if err := run(func() { res = fn(values) }); err != nil {
				return RenderResult{Diagnostics: []Diagnostic{{Message: err.Error()}}}
			}
			return res
		}
	}
	if fn := entry.loadFn; fn != nil {
		bindings.Load = func(text string) LoadResult {
			var res LoadResult
			if err := run(func() { res = fn(text) }); err != nil {
				return LoadResult{Diagnostics: []Diagnostic{{Message: err.Error()}}}
			}
			return res
		}
	}
	bindings.RenderText = func(values map[string]string, text string) RenderResult {
		if entry.renderTextFn == nil {
			return RenderResult{Text: text}
		}
		var res RenderResult
		if err := run(func() { res = entry.renderTextFn(values, text) }); err != nil {
			return RenderResult{Diagnostics: []Diagnostic{{Message: err.Error()}}}
		}
		return res
	}
	return bindings
}
