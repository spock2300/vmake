package api

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"sort"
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
	Name             string
	Repo             string
	HasBuild         bool
	HasClean         bool
	HasConfigureDeps bool
	HasRequires      bool
	ScriptDigest     string
}

func BindPackageSnapshot(pkg *Package) *Package {
	snapshot := *pkg
	snapshot.requires.declarations = slices.Clone(pkg.requires.declarations)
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
		execInDir(pkgName, scriptDir, func() { mainFn(pkg) })
	}
	if fn := pkg.hostGetPackageFunc(); fn != nil {
		execInDir(pkgName, scriptDir, func() { fn(pkg) })
	}
	pkg.requires.sealed = true
	*host = *BindPackageSnapshot(pkg)
	return nil
}

func BindPackageInfo(pkg *Package) BindPackageCapabilities {
	if pkg == nil {
		return BindPackageCapabilities{}
	}
	return BindPackageCapabilities{
		Name:             pkg.name,
		Repo:             pkg.repo,
		HasBuild:         pkg.hostHasBuildFuncs(),
		HasClean:         pkg.hostHasCleanFuncs(),
		HasConfigureDeps: pkg.hostHasConfigureDepsFuncs(),
		HasRequires:      len(pkg.requires.declarations) > 0,
		ScriptDigest:     pkg.scriptDigest,
	}
}

type BindConfigResult struct {
	Options                 map[string]*Option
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
	cfgCtx.recipeDir = recipeDir
	cfgCtx.compilerIndependent = &res.CompilerIndependent
	defer func() { cfgCtx.compilerIndependent = nil }()
	bindConfigGlobalFlags(cfgCtx, &res.Flags)

	pkg.hostExecConfigFuncs(recipeDir, func(fn ConfigFunc) {
		fn(cfgCtx)
	})

	opts := cfgCtx.GetOptions()
	for _, opt := range opts {
		opt.recipeDir = recipeDir
		if valErr := ValidateOption(opt); valErr != nil {
			return BindConfigResult{}, fmt.Errorf("package %s: %w", name, valErr)
		}
	}
	res.Options = opts
	res.KConfigs = cfgCtx.kconfigEntries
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
	maps.Copy(mergedOpts, in.VisibleGlobals)
	for k, opt := range in.Options {
		if opt != nil && opt.IsGlobal() {
			if _, ok := in.VisibleGlobals[k]; ok {
				continue
			}
		}
		mergedOpts[k] = opt
	}

	applyCtx := NewConfigContextWithPackage(name, in.Package)
	applyCtx.applyPhase = true
	applyCtx.hostPackage = in.HostPackage
	applyCtx.chipProfile = in.ChipProfile
	applyCtx.chipProfileSet = in.ChipProfile.Name != ""
	applyCtx.SetOptions(mergedOpts)
	applyCtx.SetCfgVals(in.Values)
	bindConfigGlobalFlags(applyCtx, &res.Flags)

	optNames := make([]string, 0, len(in.Options))
	for optName := range in.Options {
		optNames = append(optNames, optName)
	}
	sort.Strings(optNames)
	for _, optName := range optNames {
		opt := in.Options[optName]
		if opt == nil || opt.OnApply() == nil {
			continue
		}
		val, ok := in.Values[optName]
		if !ok || val == nil {
			val = opt.Default()
		}
		val = NormalizeOptionValue(opt, val)
		vlog.Debug("  %s/%s = %v", name, optName, val)
		applyCtx.recipeDir = opt.recipeDir
		execInDir(name, applyCtx.RecipeDir(), func() { opt.OnApply()(applyCtx, val) })
	}

	res.DefaultVisibilityHidden = applyCtx.defaultVisibilityHidden
	res.ProvidedLinkerScript = applyCtx.providedLinkerScript
	return res, nil
}

func BindEvalShowIf(pkgName string, opt *Option, values map[string]any, options map[string]*Option) (visible bool, err error) {
	if opt == nil || opt.ShowIf() == nil {
		return true, nil
	}
	defer recoverScriptError(pkgName, &err)
	cfgCtx := NewConfigContext(pkgName)
	cfgCtx.setLenient()
	cfgCtx.SetCfgVals(values)
	cfgCtx.SetOptions(options)
	cfgCtx.recipeDir = opt.recipeDir
	execInDir(pkgName, opt.recipeDir, func() { visible = opt.ShowIf()(cfgCtx) })
	return visible, nil
}

type BindConfigureDepsInput struct {
	Facts          BindPhaseFacts
	RecipeDir      string
	Options        map[string]*Option
	Values         map[string]any
	Lookup         func(pkg, name string) (any, *Option, error)
	OptionExists   func(depPkg, option string) (bool, error)
	OptionExplicit func(depPkg, option string) (bool, error)
}

func BindEvalConfigureDeps(in BindConfigureDepsInput) (defs []DepOptionDefault, err error) {
	facts := bindPhaseFactsName(in.Facts)
	state, err := facts.stateFor(BindPhaseConfigureDeps)
	if err != nil {
		return nil, err
	}
	if !facts.Package.hostHasConfigureDepsFuncs() {
		return nil, nil
	}
	name := facts.Name
	recipeDir := in.RecipeDir
	if recipeDir == "" {
		recipeDir = facts.Package.RecipeDir()
	}
	defer recoverScriptError(name, &err)

	depCtx := NewDepConfigContext(name, facts.Dirs.SourceDir, in.Values, in.Options)
	depCtx.env.BindPhaseState = state
	depCtx.setPackage(facts.Package)
	if in.Lookup != nil {
		depCtx.setConfigLookup(in.Lookup)
	}
	if in.OptionExists != nil {
		depCtx.setOptionExists(in.OptionExists)
	}
	if in.OptionExplicit != nil {
		depCtx.setOptionExplicit(in.OptionExplicit)
	}
	facts.Package.hostExecConfigureDepsFuncs(recipeDir, func(fn ConfigureDepsFunc) {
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

func BindEvalBuild(in BindBuildInput) (res BindBuildResult, err error) {
	facts := bindPhaseFactsName(in.Facts)
	state, err := facts.stateFor(BindPhaseBuild)
	if err != nil {
		return BindBuildResult{}, err
	}
	name := facts.Name
	defer recoverScriptError(name, &err)

	buildCtx := NewBuildContext(name, in.Values)
	buildCtx.env.BindPhaseState = state
	buildCtx.env.draftCheck = in.DraftCheck
	if in.Options != nil {
		buildCtx.SetOptions(maps.Clone(in.Options))
	}
	if len(in.VisibleGlobals) > 0 || len(in.GlobalValues) > 0 {
		buildCtx.MergeGlobals(in.VisibleGlobals, in.GlobalValues)
	}
	buildCtx.setPackage(facts.Package)
	if facts.Toolchain != nil {
		flags := DefaultBuildFlags(facts.Toolchain.Name, facts.Platform.OSOrHost())
		buildCtx.SetDefaultFlags(flags.CFlags, flags.CxxFlags, flags.LdFlags)
	}
	buildCtx.env.cfgVals = buildCtx.cfgVals
	for k, v := range in.KConfigs {
		buildCtx.kconfigs[k] = v
	}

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
		buildCtx.setDepSrcDirFunc(cb.DepSrcDir)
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
		facts.Package.hostExecBuildFuncs(workDir, func(fn BuildFunc) {
			buildCtx.env.declaringBuild = true
			defer func() { buildCtx.env.declaringBuild = false }()
			fn(buildCtx)
		})
	}

	buildCtx.validateOutputBindings()
	targets := make(map[string]*Target, len(buildCtx.GetTargets()))
	for targetName, target := range buildCtx.GetTargets() {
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
		HasGenerators:        buildCtx.hostHasGenerators(),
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
	if in.Options != nil {
		acc.SetOptions(maps.Clone(in.Options))
	}
	if len(in.VisibleGlobals) > 0 || len(in.GlobalValues) > 0 {
		acc.MergeGlobals(in.VisibleGlobals, in.GlobalValues)
	}
	env.cfgVals = acc.cfgVals
	return resolvePhaseWorkDir(in.WorkDir, in.Facts)
}

func BindEvalInstall(in BindLifecycleInput) (res BindInstallResult, err error) {
	facts := bindPhaseFactsName(in.Facts)
	state, err := facts.stateFor(BindPhaseInstall)
	if err != nil {
		return BindInstallResult{}, err
	}
	name := facts.Name
	defer recoverScriptError(name, &err)

	installCtx := NewInstallContext(name, in.Values)
	installCtx.env.BindPhaseState = state
	installCtx.setPackage(facts.Package)
	workDir := bindLifecycleBase(&installCtx.ConfigAccessor, &installCtx.env, in)
	facts.Package.hostExecInstallFuncs(workDir, func(fn InstallFunc) {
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
	facts := bindPhaseFactsName(in.Facts)
	state, err := facts.stateFor(BindPhaseClean)
	if err != nil {
		return err
	}
	if !facts.Package.hostHasCleanFuncs() {
		return nil
	}
	name := facts.Name
	defer recoverScriptError(name, &err)

	cleanCtx := NewCleanContext(name, in.Values)
	cleanCtx.env.BindPhaseState = state
	cleanCtx.setPackage(facts.Package)
	workDir := bindLifecycleBase(&cleanCtx.ConfigAccessor, &cleanCtx.env, in)
	facts.Package.hostExecCleanFuncs(workDir, func(fn CleanFunc) {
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
	return ctx.hostHasGenerators()
}

func BindBuildContextGeneratedFiles(ctx *BuildContext) []string {
	if ctx == nil {
		return nil
	}
	return ctx.hostGeneratedFiles()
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
	return ctx.hostExecutedHelperStages()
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
	for k, v := range localOpts {
		mergedOpts[k] = v
	}
	for k, v := range localVals {
		mergedVals[k] = v
	}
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
}

func BindKConfigHooks(entry *KConfigEntry) BindKConfig {
	if entry == nil {
		return BindKConfig{}
	}
	return BindKConfig{
		Tree:   entry.tree,
		Eval:   entry.evalFn,
		Render: entry.renderFn,
		Load:   entry.loadFn,
		RenderText: func(values map[string]string, text string) RenderResult {
			if entry.renderTextFn == nil {
				return RenderResult{Text: text}
			}
			return entry.renderTextFn(values, text)
		},
	}
}
