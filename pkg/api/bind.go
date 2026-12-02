package api

import (
	"fmt"
	"os"
	"path/filepath"
)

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

func BindSetBuildSubGraphFunc(ctx *BuildContext, fn func(string) error) *BuildContext {
	return ctx.setBuildSubGraphFunc(fn)
}

func BindSetDepOutputFunc(ctx *BuildContext, fn func(string) string) {
	ctx.setDepOutputFunc(fn)
}

func BindSetDepBuildDirFunc(ctx *BuildContext, fn func(string) string) {
	ctx.depBuildDirFunc = fn
}

func BindTargetOutputResolver(ctx *BuildContext, fn func(ref, name string) (string, error)) {
	ctx.setTargetOutputResolver(fn)
}

type BindTargetInstallMode uint8

const (
	BindTargetInstallUnset BindTargetInstallMode = iota
	BindTargetInstallEnabled
	BindTargetInstallDisabled
)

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

func BindSubGraphs(ctx *BuildContext) []string {
	return ctx.hostSubGraphs()
}

func BindBuildContextExecutedHelperStages(ctx *BuildContext) int {
	return ctx.hostExecutedHelperStages()
}

func BindRequireContextGetRequireFuncs(ctx *RequireContext) []RequireFunc {
	return ctx.getRequireFuncs()
}

func BindPackageExecutedHelperStages(p *Package) int {
	return p.hostExecutedHelperStages()
}

func BindPackageExecBuildFuncs(p *Package, dir string, fn func(BuildFunc)) {
	p.hostExecBuildFuncs(dir, fn)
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

func BindMergeImportedOptions(localOpts map[string]*Option, localVals map[string]any, pkgs []*Package, crossContainer func(*Package) bool) (map[string]*Option, map[string]any) {
	mergedOpts := make(map[string]*Option, len(localOpts))
	mergedVals := make(map[string]any, len(localVals))
	for k, v := range localOpts {
		mergedOpts[k] = v
	}
	for k, v := range localVals {
		mergedVals[k] = v
	}
	for _, dep := range pkgs {
		if dep == nil {
			continue
		}
		cross := crossContainer != nil && crossContainer(dep)
		for k, opt := range dep.options {
			if cross && opt != nil && opt.IsInternal() {
				continue
			}
			if _, exists := mergedOpts[k]; !exists {
				mergedOpts[k] = opt
			}
		}
		for k, val := range dep.cfgVals {
			if cross {
				if opt := dep.options[k]; opt != nil && opt.IsInternal() {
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

func BindPackageExecInstallFuncs(p *Package, dir string, fn func(InstallFunc)) {
	p.hostExecInstallFuncs(dir, fn)
}

func BindPackageGeneratedFiles(p *Package) []string { return p.hostGeneratedFiles() }

func BindPackageGetPackageFunc(p *Package) PackageFunc { return p.hostGetPackageFunc() }

func BindPackageGetRequireFuncs(p *Package) []RequireFunc { return p.hostGetRequireFuncs() }

func BindPackageHasBuildFuncs(p *Package) bool { return p.hostHasBuildFuncs() }

func BindPackageHasConfigureDepsFuncs(p *Package) bool { return p.hostHasConfigureDepsFuncs() }

func BindPackageHasGenerators(p *Package) bool { return p.hostHasGenerators() }

func BindPackageResetApplyState(p *Package) { p.hostResetApplyState() }

func BindPackageRunGenerators(p *Package, sourceDir, buildDir string, onWrite func(string)) error {
	return p.hostRunGenerators(sourceDir, buildDir, onWrite)
}

func BindPackageUpdateRequireContext(p *Package, cfgVals map[string]any, options map[string]*Option) {
	p.hostUpdateRequireContext(cfgVals, options)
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
