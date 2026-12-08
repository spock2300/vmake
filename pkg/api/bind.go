package api

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/internal/buildruntime"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type BindRuntimeConfig struct {
	Dirs                    PkgDirs
	SrcCodeDir              string
	Toolchain               *toolchain.Toolchain
	Platform                Platform
	GlobalFlags             [4][]string
	DefaultVisibilityHidden bool
	HostPackage             bool
	KConfigEntries          []*KConfigEntry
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
	env.kconfigEntries = cfg.KConfigEntries
	if cfg.Budget != nil && cfg.Budget.Jobs >= 1 {
		snapshot := *cfg.Budget
		env.buildRuntime = &snapshot
	}
	if cfg.Context != nil {
		env.buildContext = cfg.Context
	}
}

func BindBuildContextRuntime(ctx *BuildContext, cfg BindRuntimeConfig) {
	if ctx == nil {
		return
	}
	applyRuntimeConfig(&ctx.env, cfg)
	ctx.env.cfgVals = ctx.cfgVals
}

func BindBuildContextGlobalFlags(ctx *BuildContext, cflags, cxxflags, ldflags, links []string) {
	if ctx == nil {
		return
	}
	ctx.env.globalCFlags = cflags
	ctx.env.globalCxxFlags = cxxflags
	ctx.env.globalLdFlags = ldflags
	ctx.env.globalLinks = links
}

func BindBuildContextRuntimeBudget(ctx *BuildContext, budget *buildruntime.Budget, goCtx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("a build context and positive build jobs budget are required")
	}
	return ctx.env.setBuildRuntime(budget, goCtx)
}

func BindBuildContextDirs(ctx *BuildContext, dirs PkgDirs, srcCodeDir string) {
	if ctx == nil {
		return
	}
	ctx.env.dirs = dirs
	if srcCodeDir != "" {
		ctx.env.srcCodeDir = srcCodeDir
	}
}

func BindBuildContextToolchain(ctx *BuildContext, tc *toolchain.Toolchain) {
	if ctx == nil {
		return
	}
	ctx.env.tc = tc
}

func BindInstallContextRuntime(ctx *InstallContext, cfg BindRuntimeConfig) {
	if ctx == nil {
		return
	}
	applyRuntimeConfig(&ctx.env, cfg)
	ctx.env.cfgVals = ctx.cfgVals
}

func BindCleanContextRuntime(ctx *CleanContext, cfg BindRuntimeConfig) {
	if ctx == nil {
		return
	}
	applyRuntimeConfig(&ctx.env, cfg)
	ctx.env.cfgVals = ctx.cfgVals
}

func BindDepConfigContextRuntime(ctx *DepConfigContext, cfg BindRuntimeConfig) {
	if ctx == nil {
		return
	}
	applyRuntimeConfig(&ctx.env, cfg)
	ctx.env.cfgVals = ctx.cfgVals
}

// BindBuildContextBeginDeclare marks the start of OnBuild declaration. The
// context is per-activation and starts empty, so nothing is reset here: a
// package may register several OnBuild callbacks and each one must keep the
// generators and linker script declared by the previous one.
func BindBuildContextBeginDeclare(ctx *BuildContext) {
	if ctx == nil {
		return
	}
	ctx.declaringBuild = true
}

func BindBuildContextEndDeclare(ctx *BuildContext) {
	if ctx == nil {
		return
	}
	ctx.declaringBuild = false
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

func BindBuildContextSetImportConfigs(ctx *BuildContext, imports []string) {
	if ctx == nil {
		return
	}
	ctx.importConfigs = imports
}

func BindConfigContextDefaultVisibilityHidden(ctx *ConfigContext) bool {
	if ctx == nil {
		return false
	}
	return ctx.defaultVisibilityHidden
}

func BindConfigContextChipProfile(ctx *ConfigContext) (ChipProfile, bool) {
	if ctx == nil || !ctx.chipProfileSet || ctx.chipProfile.Name == "" {
		return ChipProfile{}, false
	}
	return ctx.chipProfile, true
}

func BindConfigContextHostPackage(ctx *ConfigContext) (bool, bool) {
	if ctx == nil {
		return false, false
	}
	return ctx.hostPackage, ctx.hostPackageSet
}

func BindConfigContextProvidedLinkerScript(ctx *ConfigContext) string {
	if ctx == nil {
		return ""
	}
	return ctx.providedLinkerScript
}

func BindConfigContextKConfigEntries(ctx *ConfigContext) []*KConfigEntry {
	if ctx == nil {
		return nil
	}
	return ctx.kconfigEntries
}

func BindVisibilityFlags(hidden bool) (cflags, cxxflags []string) {
	if !hidden {
		return nil, nil
	}
	return []string{"-fvisibility=hidden"}, []string{"-fvisibility=hidden", "-fvisibility-inlines-hidden"}
}

func BindSetConfigLookup(accessor *ConfigAccessor, fn func(pkg, name string) (any, *Option, error)) {
	accessor.setConfigLookup(fn)
}

func BindSetGlobalCFlagsFunc(ctx *ConfigContext, fn func(...string)) {
	ctx.setGlobalCFlagsFunc(fn)
}

func BindSetGlobalCxxFlagsFunc(ctx *ConfigContext, fn func(...string)) {
	ctx.setGlobalCxxFlagsFunc(fn)
}

func BindSetGlobalLdFlagsFunc(ctx *ConfigContext, fn func(...string)) {
	ctx.setGlobalLdFlagsFunc(fn)
}

func BindSetGlobalLinksFunc(ctx *ConfigContext, fn func(...string)) {
	ctx.setGlobalLinksFunc(fn)
}

func BindSetLenient(ctx *ConfigContext) *ConfigContext {
	return ctx.setLenient()
}

func BindSetOptionExists(ctx *DepConfigContext, fn func(depPkg, option string) (bool, error)) *DepConfigContext {
	return ctx.setOptionExists(fn)
}

func BindSetOptionExplicit(ctx *DepConfigContext, fn func(depPkg, option string) (bool, error)) *DepConfigContext {
	return ctx.setOptionExplicit(fn)
}

func BindSetDepOutputFunc(ctx *BuildContext, fn func(string) string) {
	ctx.setDepOutputFunc(fn)
}

func BindSetDepBuildDirFunc(ctx *BuildContext, fn func(string) string) {
	ctx.depBuildDirFunc = fn
}

func BindActiveUseTargetOutputTarget(ctx *BuildContext) *Target {
	if ctx == nil {
		return nil
	}
	return ctx.activeOutputTarget
}

func BindTargetOutputResolver(ctx *BuildContext, fn func(ref, name string) (string, error)) {
	ctx.setTargetOutputResolver(fn)
}

func BindTargetMetaResolver(ctx *BuildContext, fn func(ref, key string) (any, bool, error)) {
	ctx.setTargetMetaResolver(fn)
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

func BindSetDepSrcDirFunc(ctx *BuildContext, fn func(string) string) {
	ctx.setDepSrcDirFunc(fn)
}

func BindSetDepPackageDirFunc(ctx *BuildContext, fn func(string) string) {
	ctx.setDepPackageDirFunc(fn)
}

func BindSetPackage(ctx *BuildContext, pkg *Package) *BuildContext {
	return ctx.setPackage(pkg)
}

func BindSetCleanPackage(ctx *CleanContext, pkg *Package) *CleanContext {
	return ctx.setPackage(pkg)
}

func BindSetInstallPackage(ctx *InstallContext, pkg *Package) *InstallContext {
	return ctx.setPackage(pkg)
}

func BindSetDepConfigPackage(ctx *DepConfigContext, pkg *Package) *DepConfigContext {
	return ctx.setPackage(pkg)
}

func BindBuildContextExecutedHelperStages(ctx *BuildContext) int {
	if ctx == nil {
		return 0
	}
	return ctx.hostExecutedHelperStages()
}

func BindRequireContextGetRequireFuncs(ctx *RequireContext) []RequireFunc {
	return ctx.getRequireFuncs()
}

// BindPackageExecBuildFuncs runs the package's OnBuild callbacks. Declaring a
// build is what makes GenerateFile/Generate/WriteBuildFile defer their work to
// scheduler execution instead of writing immediately.
func BindPackageExecBuildFuncs(p *Package, dir string, fn func(BuildFunc)) {
	p.hostExecBuildFuncs(dir, func(bf BuildFunc) {
		fn(func(ctx *BuildContext) {
			BindBuildContextBeginDeclare(ctx)
			defer BindBuildContextEndDeclare(ctx)
			bf(ctx)
		})
	})
}

func BindPackageExecCleanFuncs(p *Package, dir string, fn func(CleanFunc)) {
	p.hostExecCleanFuncs(dir, fn)
}

func BindPackageExecConfigFuncs(p *Package, dir string, fn func(ConfigFunc)) {
	p.hostExecConfigFuncs(dir, fn)
}

func BindPackageExecConfigureDepsFuncs(p *Package, dir string, fn func(ConfigureDepsFunc)) {
	p.hostExecConfigureDepsFuncs(dir, fn)
}

func BindPackageExecInstallFuncs(p *Package, dir string, fn func(InstallFunc)) {
	p.hostExecInstallFuncs(dir, fn)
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

func BindPackageGetPackageFunc(p *Package) PackageFunc { return p.hostGetPackageFunc() }

func BindPackageGetRequireFuncs(p *Package) []RequireFunc { return p.hostGetRequireFuncs() }

func BindPackageHasBuildFuncs(p *Package) bool { return p.hostHasBuildFuncs() }

func BindPackageHasConfigureDepsFuncs(p *Package) bool { return p.hostHasConfigureDepsFuncs() }

func BindPackageEvalRequires(p *Package, cfgVals map[string]any, options map[string]*Option) []RequireInfo {
	return p.hostEvalRequires(cfgVals, options)
}

func BindCfgVals(accessor *ConfigAccessor) map[string]any {
	return accessor.cfgVals
}

func BindOptions(accessor *ConfigAccessor) map[string]*Option {
	return accessor.options
}

func BindSetCfgVals(accessor *ConfigAccessor, vals map[string]any) {
	accessor.cfgVals = vals
}

func BindSetOptions(accessor *ConfigAccessor, options map[string]*Option) {
	accessor.options = options
}

func BindPackageName(p *Package) string {
	return p.name
}

func BindPackageRepo(p *Package) string {
	return p.repo
}

func BindScriptDigest(p *Package, digest string) {
	if p == nil {
		return
	}
	p.scriptDigest = digest
}

func BindGetScriptDigest(p *Package) string {
	if p == nil {
		return ""
	}
	return p.scriptDigest
}

type BindScriptModule struct {
	ContainerID string
	Dir         string
}

func BindScriptModules(p *Package, modules map[string]BindScriptModule) {
	if p == nil {
		return
	}
	if len(modules) == 0 {
		p.scriptModules = nil
		return
	}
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
	p.scriptModules = bound
}

func BindEnsureKConfigPreset(
	entry *KConfigEntry,
	fallbackSrcDir string,
	requirePreset bool,
	runMake func(dir string, extraEnv map[string]string, args ...string) error,
) (bool, error) {
	srcDir := fallbackSrcDir
	if srcDir == "" && entry != nil {
		srcDir = entry.SrcDir()
	}
	if srcDir == "" {
		return false, nil
	}
	configName := ".config"
	if entry != nil && entry.ConfigPath() != "" {
		configName = entry.ConfigPath()
	}
	configPath := filepath.Join(srcDir, configName)
	if info, err := os.Stat(configPath); err == nil && info.Size() > 0 {
		return false, nil
	}
	preset := ""
	if entry != nil {
		if entry.SelectedPreset() != "" {
			preset = entry.SelectedPreset()
		} else {
			preset = entry.DefaultPreset()
		}
	}
	if preset == "" {
		if requirePreset {
			return false, fmt.Errorf("no kconfig preset selected; configure one via AddKConfig().SetDefaultPreset(...) or vmake config")
		}
		return false, nil
	}
	var extraEnv map[string]string
	if configName != ".config" {
		extraEnv = map[string]string{"KCONFIG_CONFIG": filepath.ToSlash(configPath)}
	}
	if err := runMake(srcDir, extraEnv, preset); err != nil {
		return false, err
	}
	if entry != nil {
		if err := ApplyKConfigPatches(configPath, entry.Patches()); err != nil {
			return false, fmt.Errorf("apply kconfig patches: %w", err)
		}
	}
	return true, nil
}

func BindChipTargetsApply(profile ChipProfile, toolchainName string, lookupTriple func(string) string) bool {
	if profile.Name == "" {
		return false
	}
	if profile.PreferredToolchain == "" || toolchainName == profile.PreferredToolchain {
		return true
	}
	if toolchainName == "" || toolchainName == "host" {
		return false
	}
	if lookupTriple == nil {
		return true
	}
	triple := lookupTriple(toolchainName)
	return triple == "" || triple == profile.TargetTriple
}

type BindKConfig struct {
	Tree   *KConfigTree
	Eval   func(map[string]string) EvalResult
	Render func(map[string]string) RenderResult
	Load   func(string) LoadResult
}

func BindKConfigTree(entry *KConfigEntry) BindKConfig {
	if entry == nil {
		return BindKConfig{}
	}
	return BindKConfig{
		Tree:   entry.tree,
		Eval:   entry.evalFn,
		Render: entry.renderFn,
		Load:   entry.loadFn,
	}
}

func BindKConfigResult(ctx *BuildContext, name string, result *KConfigResult) {
	if ctx == nil {
		return
	}
	if ctx.kconfigs == nil {
		ctx.kconfigs = make(map[string]*KConfigResult)
	}
	ctx.kconfigs[name] = result
}

func BindBuildContextWarnings(ctx *BuildContext) []string {
	if ctx == nil || len(ctx.warnings) == 0 {
		return nil
	}
	return append([]string(nil), ctx.warnings...)
}

func BindKConfigRenderText(entry *KConfigEntry, values map[string]string, text string) RenderResult {
	if entry == nil || entry.renderTextFn == nil {
		return RenderResult{Text: text}
	}
	return entry.renderTextFn(values, text)
}

func BindKConfigReadFile(entry *KConfigEntry) (string, bool) {
	if entry == nil || entry.SrcDir() == "" {
		return "", false
	}
	name := entry.ConfigPath()
	if name == "" {
		name = ".config"
	}
	data, err := os.ReadFile(filepath.Join(entry.SrcDir(), name))
	if err != nil {
		return "", false
	}
	return string(data), true
}
