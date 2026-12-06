package api

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
)

func BindSetScriptRebind(p *Package, fn func(*Package)) {
	if p != nil {
		p.rebindForUnit = fn
	}
}

func BindClonePackageForUnit(src *Package) *Package {
	if src == nil {
		return nil
	}
	if src.rebindForUnit != nil {
		cp := NewPackage()
		cp.PackageMeta = src.PackageMeta
		cp.scriptDir = src.scriptDir
		cp.scriptDigest = src.scriptDigest
		cp.scriptModules = maps.Clone(src.scriptModules)
		cp.rebindForUnit = src.rebindForUnit
		src.rebindForUnit(cp)
		return cp
	}
	cp := &Package{
		PackageMeta:    src.PackageMeta,
		ConfigAccessor: NewConfigAccessor(nil, nil),
		gitURLs:        append([]string(nil), src.gitURLs...),
		homepage:       src.homepage,
		description:    src.description,
		license:        src.license,
		versions:       maps.Clone(src.versions),
		submodules:     src.submodules,
		baseRequires:   append([]RequireInfo(nil), src.baseRequires...),
		requireFuncs:   append([]RequireFunc(nil), src.requireFuncs...),
		configFuncs:    append([]ConfigFunc(nil), src.configFuncs...),
		configureDepsFuncs: append([]ConfigureDepsFunc(nil), src.configureDepsFuncs...),
		buildFuncs:     append([]BuildFunc(nil), src.buildFuncs...),
		installFuncs:   append([]InstallFunc(nil), src.installFuncs...),
		cleanFuncs:     append([]CleanFunc(nil), src.cleanFuncs...),
		packageFunc:    src.packageFunc,
		scriptDir:      src.scriptDir,
		srcCodeDir:     src.srcCodeDir,
		deps:           make(map[string]*InstalledPackage),
		patches:        append([]string(nil), src.patches...),
		scriptDigest:   src.scriptDigest,
		scriptModules:  maps.Clone(src.scriptModules),
	}
	cp.requires.AddInfos(src.requires.Get()...)
	if len(src.kconfigEntries) > 0 {
		cp.kconfigEntries = make([]*KConfigEntry, len(src.kconfigEntries))
		for i, k := range src.kconfigEntries {
			if k == nil {
				continue
			}
			kc := *k
			kc.patchValues = maps.Clone(k.patchValues)
			kc.presets = append([]string(nil), k.presets...)
			kc.env = maps.Clone(k.env)
			kc.forced = maps.Clone(k.forced)
			kc.hidden = append([]string(nil), k.hidden...)
			kc.menuconfigArgs = append([]string(nil), k.menuconfigArgs...)
			cp.kconfigEntries[i] = &kc
		}
	}
	return cp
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
