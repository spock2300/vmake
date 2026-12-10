package api

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sort"
	"sync"

	"github.com/spock2300/vmake/internal/buildruntime"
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

type BindRuntimeConfig struct {
	Dirs                    PkgDirs
	SrcCodeDir              string
	Toolchain               *toolchain.Toolchain
	Platform                Platform
	GlobalFlags             [4][]string
	DefaultVisibilityHidden bool
	HostPackage             bool
	CompilerIndependent     bool
	EnsureConfig            func(srcDir string, runMake func(dir string, extraEnv map[string]string, args ...string) error) (bool, error)
	Budget                  *buildruntime.Budget
	Context                 context.Context
}

func applyRuntimeConfig(env *runtimeEnv, cfg BindRuntimeConfig) {
	env.dirs = cfg.Dirs
	env.srcCodeDir = cfg.SrcCodeDir
	env.tc = cfg.Toolchain
	env.platform = cfg.Platform
	env.globalCFlags = cfg.GlobalFlags[0]
	env.globalCxxFlags = cfg.GlobalFlags[1]
	env.globalLdFlags = cfg.GlobalFlags[2]
	env.globalLinks = cfg.GlobalFlags[3]
	env.defaultVisibilityHidden = cfg.DefaultVisibilityHidden
	env.hostPackage = cfg.HostPackage
	env.compilerIndependent = cfg.CompilerIndependent
	env.ensureConfigFn = cfg.EnsureConfig
	if cfg.Budget != nil && cfg.Budget.Jobs >= 1 {
		snapshot := *cfg.Budget
		env.buildRuntime = &snapshot
	}
	if cfg.Context != nil {
		env.buildContext = cfg.Context
	}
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

func BindInitScriptPackage(
	pkg *Package,
	name string,
	scriptDir string,
	digest string,
	modules map[string]BindScriptModule,
	mainFn func(*Package),
) (err error) {
	if pkg == nil {
		return nil
	}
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
		RunScriptSafe(pkgName, func() {
			mainFn(pkg)
		})
	}
	if fn := pkg.hostGetPackageFunc(); fn != nil {
		RunScriptSafe(pkgName, func() {
			fn(pkg)
		})
	}
	if reqFuncs := pkg.hostGetRequireFuncs(); len(reqFuncs) > 0 {
		ctx := NewRequireContextForConfig(pkgName, nil, nil, reqFuncs)
		for _, fn := range reqFuncs {
			RunScriptSafe(pkgName, func() {
				fn(ctx)
			})
		}
		pkg.GetRequires().AddInfos(ctx.GetRequires()...)
	}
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
		HasRequires:      len(pkg.hostGetRequireFuncs()) > 0,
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

func resolvePhaseWorkDir(workDir string, dirs PkgDirs) string {
	if workDir != "" {
		return workDir
	}
	return dirs.SourceDir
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
	cfgCtx.compilerIndependent = &res.CompilerIndependent
	defer func() { cfgCtx.compilerIndependent = nil }()
	bindConfigGlobalFlags(cfgCtx, &res.Flags)

	pkg.hostExecConfigFuncs(recipeDir, func(fn ConfigFunc) {
		fn(cfgCtx)
	})

	opts := cfgCtx.GetOptions()
	for _, opt := range opts {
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
		RunScriptSafe(name, func() { opt.OnApply()(applyCtx, val) })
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
	return opt.ShowIf()(cfgCtx), nil
}

func BindEvalRequires(pkg *Package, cfgVals map[string]any, options map[string]*Option) (reqs []RequireInfo, err error) {
	if pkg == nil {
		return nil, nil
	}
	defer recoverScriptError(pkg.FullName(), &err)
	return pkg.hostEvalRequires(cfgVals, options), nil
}

type BindConfigureDepsInput struct {
	CompilerIndependent bool
	Package             *Package
	Name                string
	RecipeDir           string
	SourceDir           string
	Options             map[string]*Option
	Values              map[string]any
	Lookup              func(pkg, name string) (any, *Option, error)
	OptionExists        func(depPkg, option string) (bool, error)
	OptionExplicit      func(depPkg, option string) (bool, error)
}

func BindEvalConfigureDeps(in BindConfigureDepsInput) (defs []DepOptionDefault, err error) {
	if in.Package == nil || !in.Package.hostHasConfigureDepsFuncs() {
		return nil, nil
	}
	name := in.Name
	if name == "" {
		name = in.Package.FullName()
	}
	recipeDir := in.RecipeDir
	if recipeDir == "" {
		recipeDir = in.Package.RecipeDir()
	}
	srcDir := in.SourceDir
	if srcDir == "" {
		srcDir = recipeDir
	}
	defer recoverScriptError(name, &err)

	depCtx := NewDepConfigContext(name, srcDir, in.Values, in.Options)
	depCtx.setPackage(in.Package)
	depCtx.env.compilerIndependent = in.CompilerIndependent
	if in.Lookup != nil {
		depCtx.setConfigLookup(in.Lookup)
	}
	if in.OptionExists != nil {
		depCtx.setOptionExists(in.OptionExists)
	}
	if in.OptionExplicit != nil {
		depCtx.setOptionExplicit(in.OptionExplicit)
	}
	in.Package.hostExecConfigureDepsFuncs(recipeDir, func(fn ConfigureDepsFunc) {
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
	Package        *Package
	Name           string
	WorkDir        string
	Runtime        BindRuntimeConfig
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
	name := in.Name
	if name == "" && in.Package != nil {
		name = in.Package.FullName()
	}
	defer recoverScriptError(name, &err)

	buildCtx := NewBuildContext(name, in.Values)
	if in.Options != nil {
		buildCtx.SetOptions(maps.Clone(in.Options))
	}
	if len(in.VisibleGlobals) > 0 || len(in.GlobalValues) > 0 {
		buildCtx.MergeGlobals(in.VisibleGlobals, in.GlobalValues)
	}
	if in.Package != nil {
		buildCtx.setPackage(in.Package)
	}
	if in.Runtime.Toolchain != nil {
		flags := DefaultBuildFlags(in.Runtime.Toolchain.Name, in.Runtime.Platform.OSOrHost())
		buildCtx.SetDefaultFlags(flags.CFlags, flags.CxxFlags, flags.LdFlags)
	}
	applyRuntimeConfig(&buildCtx.env, in.Runtime)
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

	if in.Package != nil {
		workDir := resolvePhaseWorkDir(in.WorkDir, in.Runtime.Dirs)
		in.Package.hostExecBuildFuncs(workDir, func(fn BuildFunc) {
			buildCtx.declaringBuild = true
			defer func() { buildCtx.declaringBuild = false }()
			fn(buildCtx)
		})
	}

	targets := make(map[string]*Target, len(buildCtx.GetTargets()))
	for targetName, target := range buildCtx.GetTargets() {
		if in.Runtime.CompilerIndependent {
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
	Package        *Package
	Name           string
	WorkDir        string
	Runtime        BindRuntimeConfig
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
	applyRuntimeConfig(env, in.Runtime)
	env.cfgVals = acc.cfgVals
	return resolvePhaseWorkDir(in.WorkDir, in.Runtime.Dirs)
}

func BindEvalInstall(in BindLifecycleInput) (res BindInstallResult, err error) {
	if in.Package == nil {
		return BindInstallResult{}, nil
	}
	name := in.Name
	if name == "" {
		name = in.Package.FullName()
	}
	defer recoverScriptError(name, &err)

	installCtx := NewInstallContext(name, in.Values)
	installCtx.setPackage(in.Package)
	workDir := bindLifecycleBase(&installCtx.ConfigAccessor, &installCtx.env, in)
	in.Package.hostExecInstallFuncs(workDir, func(fn InstallFunc) {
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
	if in.Package == nil || !in.Package.hostHasCleanFuncs() {
		return nil
	}
	name := in.Name
	if name == "" {
		name = in.Package.FullName()
	}
	defer recoverScriptError(name, &err)

	cleanCtx := NewCleanContext(name, in.Values)
	cleanCtx.setPackage(in.Package)
	workDir := bindLifecycleBase(&cleanCtx.ConfigAccessor, &cleanCtx.env, in)
	in.Package.hostExecCleanFuncs(workDir, func(fn CleanFunc) {
		fn(cleanCtx)
	})
	return nil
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

var errNamedOutputNotFound = errors.New("named output not found")

type namedOutputNotFoundError struct {
	msg string
}

func (e namedOutputNotFoundError) Error() string { return e.msg }

func (e namedOutputNotFoundError) Is(target error) bool {
	return target == errNamedOutputNotFound
}

func BindNamedOutputNotFoundError(targetName, outputName string) error {
	if outputName == "" {
		return namedOutputNotFoundError{msg: fmt.Sprintf("TargetVoid %q declares no outputs; call AddOutputs/AddNamedOutput or pass a named output", targetName)}
	}
	return namedOutputNotFoundError{msg: fmt.Sprintf("target %q has no named output %q", targetName, outputName)}
}

func BindIsNamedOutputNotFound(err error) bool {
	return errors.Is(err, errNamedOutputNotFound)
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
