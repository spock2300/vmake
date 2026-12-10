package api

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/spock2300/vmake/internal/exec"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type pkgBase struct {
	pkgName string
}

func (b *pkgBase) PackageName() string {
	return b.pkgName
}

type ConfigContext struct {
	ConfigAccessor
	pkgBase
	pkg                     *Package
	addGlobalCFlags         func(...string)
	addGlobalCxxFlags       func(...string)
	addGlobalLdFlags        func(...string)
	addGlobalLinks          func(...string)
	defaultVisibilityHidden bool
	applyPhase              bool
	chipProfile             ChipProfile
	chipProfileSet          bool
	hostPackage             bool
	hostPackageSet          bool
	compilerIndependent     *bool
	providedLinkerScript    string
	kconfigEntries          []*KConfigEntry
}

func NewConfigContext(pkgName string) *ConfigContext {
	ctx := &ConfigContext{
		ConfigAccessor: NewConfigAccessor(nil, nil),
		pkgBase:        pkgBase{pkgName: pkgName},
	}
	ctx.setStrictOwner(pkgName)
	return ctx
}

func NewConfigContextWithPackage(pkgName string, pkg *Package) *ConfigContext {
	ctx := &ConfigContext{
		ConfigAccessor: NewConfigAccessor(nil, nil),
		pkgBase:        pkgBase{pkgName: pkgName},
		pkg:            pkg,
	}
	ctx.setStrictOwner(pkgName)
	return ctx
}

func (ctx *ConfigContext) setLenient() *ConfigContext {
	ctx.strict = false
	ctx.owner = ""
	ctx.lenientCross = true
	return ctx
}

func (ctx *ConfigContext) setGlobalCFlagsFunc(fn func(...string)) *ConfigContext {
	ctx.addGlobalCFlags = fn
	return ctx
}

func (ctx *ConfigContext) setGlobalCxxFlagsFunc(fn func(...string)) *ConfigContext {
	ctx.addGlobalCxxFlags = fn
	return ctx
}

func (ctx *ConfigContext) setGlobalLdFlagsFunc(fn func(...string)) *ConfigContext {
	ctx.addGlobalLdFlags = fn
	return ctx
}

func (ctx *ConfigContext) setGlobalLinksFunc(fn func(...string)) *ConfigContext {
	ctx.addGlobalLinks = fn
	return ctx
}

func (ctx *ConfigContext) AddGlobalCFlags(flags ...any) {
	if strs := flattenAny(flags); len(strs) > 0 && ctx.addGlobalCFlags != nil {
		ctx.addGlobalCFlags(strs...)
	}
}

func (ctx *ConfigContext) AddGlobalCxxFlags(flags ...any) {
	if strs := flattenAny(flags); len(strs) > 0 && ctx.addGlobalCxxFlags != nil {
		ctx.addGlobalCxxFlags(strs...)
	}
}

func (ctx *ConfigContext) AddGlobalLdFlags(flags ...any) {
	if strs := flattenAny(flags); len(strs) > 0 && ctx.addGlobalLdFlags != nil {
		ctx.addGlobalLdFlags(strs...)
	}
}

func (ctx *ConfigContext) AddGlobalLinks(links ...any) {
	if strs := flattenAny(links); len(strs) > 0 && ctx.addGlobalLinks != nil {
		ctx.addGlobalLinks(strs...)
	}
}

func (ctx *ConfigContext) AddGlobalDefines(defines ...any) {
	strs := flattenAny(defines)
	if len(strs) == 0 {
		return
	}
	flags := make([]string, len(strs))
	for i, d := range strs {
		if strings.HasPrefix(d, "-D") {
			flags[i] = d
		} else {
			flags[i] = "-D" + d
		}
	}
	ctx.AddGlobalCFlags(flags)
	ctx.AddGlobalCxxFlags(flags)
}

func (ctx *ConfigContext) SetDefaultVisibilityHidden() *ConfigContext {
	if ctx.pkg == nil {
		fatalScript(ctx.PackageName(), "SetDefaultVisibilityHidden", "no package associated with context")
	}
	ctx.defaultVisibilityHidden = true
	return ctx
}

func (ctx *ConfigContext) SetChipProfile(profile ChipProfile) *ConfigContext {
	if ctx.pkg == nil {
		fatalScript(ctx.PackageName(), "SetChipProfile", "no package associated with context")
	}
	if ctx.applyPhase {
		fatalScript(ctx.PackageName(), "SetChipProfile", "cannot call SetChipProfile inside OnApply; declare it in OnConfig")
	}
	profile.Name = strings.TrimSpace(profile.Name)
	profile.PreferredToolchain = strings.TrimSpace(profile.PreferredToolchain)
	profile.TargetOS = strings.TrimSpace(profile.TargetOS)
	profile.TargetTriple = strings.TrimSpace(profile.TargetTriple)
	if profile.Name == "" {
		fatalScript(ctx.PackageName(), "SetChipProfile", "chip name must not be empty")
	}
	if ctx.hostPackage {
		fatalScript(ctx.PackageName(), "SetChipProfile", "cannot call SetChipProfile on a host package")
	}
	ctx.chipProfile = profile
	ctx.chipProfileSet = true
	return ctx
}

func (ctx *ConfigContext) SetCompilerIndependent(v bool) *ConfigContext {
	if ctx.compilerIndependent == nil {
		fatalScript(ctx.PackageName(), "SetCompilerIndependent", "declare compiler independence in OnConfig only")
	}
	*ctx.compilerIndependent = v
	return ctx
}

func (ctx *ConfigContext) SetHostPackage(v bool) *ConfigContext {
	if ctx.pkg == nil {
		fatalScript(ctx.PackageName(), "SetHostPackage", "no package associated with context")
	}
	if ctx.applyPhase {
		fatalScript(ctx.PackageName(), "SetHostPackage", "cannot call SetHostPackage inside OnApply; declare it in OnConfig")
	}
	if v {
		if ctx.chipProfile.Name != "" {
			fatalScript(ctx.PackageName(), "SetHostPackage", "cannot call SetHostPackage(true) on a package with SetChipProfile")
		}
		for _, opt := range ctx.options {
			if opt != nil && opt.IsGlobal() {
				fatalScript(ctx.PackageName(), "SetHostPackage", "host package cannot declare GlobalOption %q", opt.Name())
			}
		}
	}
	ctx.hostPackage = v
	ctx.hostPackageSet = true
	return ctx
}

func (ctx *ConfigContext) SetProvidedLinkerScript(path string) *ConfigContext {
	if ctx.providedLinkerScript != "" {
		fatalScript(ctx.PackageName(), "SetProvidedLinkerScript", "linker script already set to %s", ctx.providedLinkerScript)
	}
	ctx.providedLinkerScript = path
	return ctx
}

func (ctx *ConfigContext) KConfig(name string) *KConfigEntry {
	if ctx.pkg == nil {
		fatalScript(ctx.PackageName(), "KConfig", "no package associated with context (name=%s)", name)
		return nil
	}
	if len(ctx.kconfigEntries) > 0 {
		fatalScript(ctx.PackageName(), "AddKConfig", "only one kconfig entry per package is supported (existing: %q)", ctx.kconfigEntries[0].name)
	}
	k := &KConfigEntry{name: name}
	ctx.kconfigEntries = append(ctx.kconfigEntries, k)
	return k
}

func (ctx *ConfigContext) SetConfigValue(name string, val any) *ConfigContext {
	if strings.ContainsAny(name, "/:") {
		fatalScript(ctx.PackageName(), "SetConfigValue", "config key %q must not contain '/' or ':'; cross-package writes are not supported", name)
	}
	ctx.cfgVals[name] = val
	return ctx
}

func (ctx *ConfigContext) GetOptions() map[string]*Option {
	return ctx.options
}

func (ctx *ConfigContext) Toolchains() []string {
	tcs, err := toolchain.GetManager().ListToolchains()
	if err != nil {
		fatalScript(ctx.PackageName(), "Toolchains", "%v", err)
	}
	names := make([]string, 0, len(tcs))
	for name := range tcs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (ctx *ConfigContext) GlobalOption(name string) *Option {
	if ctx.hostPackage {
		fatalScript(ctx.PackageName(), "GlobalOption", "host package cannot declare GlobalOption %q", name)
	}
	opt := ctx.Option(name)
	opt.group = GroupGlobal
	return opt
}

func (ctx *ConfigContext) ToolchainOption() *Option {
	return ctx.Option(ToolchainOptionName).
		SetType(OptionChoice).
		SetDefault("host").
		SetDescription("Build toolchain").
		SetValues(ctx.Toolchains()...)
}

func (ctx *ConfigContext) RecipeDir() string {
	if ctx.pkg == nil {
		return ""
	}
	return ctx.pkg.RecipeDir()
}

func (ctx *ConfigContext) ScriptModuleDir(modulePath string) string {
	if ctx.pkg == nil {
		fatalScript(ctx.PackageName(), "ScriptModuleDir", "no package associated with context")
	}
	return ctx.pkg.ScriptModuleDir(modulePath)
}

func (ctx *ConfigContext) ScriptModulePackage(modulePath, relPkg string) string {
	if ctx.pkg == nil {
		fatalScript(ctx.PackageName(), "ScriptModulePackage", "no package associated with context")
	}
	return ctx.pkg.ScriptModulePackage(modulePath, relPkg)
}

type DepOptionDefault struct {
	Dep    string
	Option string
	Value  any
}

type DepConfigContext struct {
	ConfigAccessor
	pkgBase
	pkg            *Package
	env            runtimeEnv
	sourceDir      string
	defaults       []DepOptionDefault
	optionExists   func(depPkg, option string) (bool, error)
	optionExplicit func(depPkg, option string) (bool, error)
}

func NewDepConfigContext(pkgName, sourceDir string, cfgVals map[string]any, options map[string]*Option) *DepConfigContext {
	ctx := &DepConfigContext{
		ConfigAccessor: NewConfigAccessor(cfgVals, options),
		pkgBase:        pkgBase{pkgName: pkgName},
		env:            runtimeEnv{pkgName: pkgName, dirs: PkgDirs{SourceDir: sourceDir}},
		sourceDir:      sourceDir,
	}
	ctx.setStrictOwner(pkgName)
	ctx.lockOptionDeclaration()
	return ctx
}

func (ctx *DepConfigContext) setPackage(pkg *Package) *DepConfigContext {
	ctx.pkg = pkg
	return ctx
}

func (ctx *DepConfigContext) setOptionExists(fn func(depPkg, option string) (bool, error)) *DepConfigContext {
	ctx.optionExists = fn
	return ctx
}

func (ctx *DepConfigContext) setOptionExplicit(fn func(depPkg, option string) (bool, error)) *DepConfigContext {
	ctx.optionExplicit = fn
	return ctx
}

func (ctx *DepConfigContext) RecipeDir() string {
	if dir := ctx.env.recipeDir(ctx.pkg); dir != "" {
		return dir
	}
	return ctx.sourceDir
}

func (ctx *DepConfigContext) SourceDir() string {
	if ctx.env.srcCodeDir != "" {
		return ctx.env.srcCodeDir
	}
	if ctx.sourceDir != "" {
		return ctx.sourceDir
	}
	return ctx.env.sourceDir(ctx.pkg)
}

func (ctx *DepConfigContext) Toolchain() *toolchain.Toolchain {
	return ctx.env.toolchainFor("Toolchain")
}

func (ctx *DepConfigContext) TargetOS() string {
	if ctx.env.platform.OS == "" && ctx.env.tc == nil && ctx.pkg == nil {
		return ""
	}
	return ctx.env.targetOS()
}

func (ctx *DepConfigContext) TargetTriple() string {
	return ctx.env.targetTriple()
}

func (ctx *DepConfigContext) ScriptModuleDir(modulePath string) string {
	if ctx.pkg == nil {
		fatalScript(ctx.PackageName(), "ScriptModuleDir", "no package associated with context")
	}
	return ctx.pkg.ScriptModuleDir(modulePath)
}

func (ctx *DepConfigContext) ScriptModulePackage(modulePath, relPkg string) string {
	if ctx.pkg == nil {
		fatalScript(ctx.PackageName(), "ScriptModulePackage", "no package associated with context")
	}
	return ctx.pkg.ScriptModulePackage(modulePath, relPkg)
}

func (ctx *DepConfigContext) HasOption(depPkg, option string) bool {
	depPkg = strings.TrimSpace(depPkg)
	option = strings.TrimSpace(option)
	if depPkg == "" {
		fatalScript(ctx.PackageName(), "HasOption", "dependency package name must not be empty")
	}
	if option == "" || strings.Contains(option, "/") {
		fatalScript(ctx.PackageName(), "HasOption", "invalid dependency option name %q (must not be empty or contain '/')", option)
	}
	if ctx.optionExists == nil {
		fatalScript(ctx.PackageName(), "HasOption", "dependency option lookup is not configured")
	}
	exists, err := ctx.optionExists(depPkg, option)
	if err != nil {
		fatalScript(ctx.PackageName(), "HasOption", "%v", err)
	}
	return exists
}

func (ctx *DepConfigContext) IsExplicit(depPkg, option string) bool {
	depPkg = strings.TrimSpace(depPkg)
	option = strings.TrimSpace(option)
	if depPkg == "" {
		fatalScript(ctx.PackageName(), "IsExplicit", "dependency package name must not be empty")
	}
	if option == "" || strings.Contains(option, "/") {
		fatalScript(ctx.PackageName(), "IsExplicit", "invalid dependency option name %q (must not be empty or contain '/')", option)
	}
	if ctx.optionExplicit == nil {
		fatalScript(ctx.PackageName(), "IsExplicit", "dependency option explicit lookup is not configured")
	}
	explicit, err := ctx.optionExplicit(depPkg, option)
	if err != nil {
		fatalScript(ctx.PackageName(), "IsExplicit", "%v", err)
	}
	return explicit
}

func (ctx *DepConfigContext) SetDefault(depPkg, option string, val any) *DepConfigContext {
	depPkg = strings.TrimSpace(depPkg)
	option = strings.TrimSpace(option)
	if depPkg == "" {
		fatalScript(ctx.PackageName(), "SetDefault", "dependency package name must not be empty")
	}
	if option == "" || strings.Contains(option, "/") {
		fatalScript(ctx.PackageName(), "SetDefault", "invalid dependency option name %q (must not be empty or contain '/')", option)
	}
	if val == nil {
		fatalScript(ctx.PackageName(), "SetDefault", "default value for %s/%s must not be nil", depPkg, option)
	}
	ctx.defaults = append(ctx.defaults, DepOptionDefault{
		Dep:    depPkg,
		Option: option,
		Value:  val,
	})
	return ctx
}

func (ctx *DepConfigContext) Defaults() []DepOptionDefault {
	return append([]DepOptionDefault(nil), ctx.defaults...)
}

type BuildContext struct {
	ConfigAccessor
	*TargetRegistry
	*InstallItemHolder
	pkgBase
	pkg                  *Package
	env                  runtimeEnv
	genConfigHeader      bool
	genConfigDefines     bool
	importConfigs        []string
	depOutputFunc        func(depRef string) string
	depBuildDirFunc      func(depRef string) string
	targetOutputResolver func(caller *Target, ref, name string) (string, error)
	targetMetaResolver   func(ref, key string) (any, bool, error)
	depSrcDirFunc        func(depRef string) string
	depPackageDirFunc    func(depRef string) string
	kconfigs             map[string]*KConfigResult
	warnings             []string
	declaringBuild       bool
	generators           []buildGenerator
	onGenWrite           func(string)
	providedLinkerScript string
}

func NewBuildContext(pkgName string, cfgVals map[string]any) *BuildContext {
	ctx := &BuildContext{
		ConfigAccessor:    NewConfigAccessor(cfgVals, nil),
		TargetRegistry:    newOwnedTargetRegistry(pkgName),
		InstallItemHolder: &InstallItemHolder{},
		pkgBase:           pkgBase{pkgName: pkgName},
		env:               runtimeEnv{pkgName: pkgName, cfgVals: cfgVals},
	}
	ctx.TargetRegistry.ownerCtx = ctx
	ctx.setStrictOwner(pkgName)
	ctx.ConfigAccessor.lockOptionDeclaration()
	ctx.kconfigs = make(map[string]*KConfigResult)
	return ctx
}

func (ctx *BuildContext) KConfigResult(name string) (*KConfigResult, bool) {
	result, ok := ctx.kconfigs[name]
	return result, ok
}

func (ctx *BuildContext) Warn(format string, args ...any) *BuildContext {
	msg := format
	if len(args) > 0 {
		msg = fmt.Sprintf(format, args...)
	}
	if msg != "" {
		ctx.warnings = append(ctx.warnings, msg)
	}
	return ctx
}

func (ctx *BuildContext) requirePkg(op string) *Package {
	if ctx.pkg == nil {
		fatalScript(ctx.PackageName(), op, "no package associated with context")
	}
	return ctx.pkg
}

func (ctx *BuildContext) RecipeDir() string {
	return ctx.env.recipeDir(ctx.pkg)
}

func (ctx *BuildContext) SourceDir() string {
	return ctx.env.sourceDir(ctx.pkg)
}

func (ctx *BuildContext) BuildDir() string {
	return ctx.env.dirs.BuildDir
}

func (ctx *BuildContext) InstallDir() string {
	return ctx.env.dirs.InstallDir
}

func (ctx *BuildContext) Toolchain() *toolchain.Toolchain {
	return ctx.env.toolchainFor("Toolchain")
}

func (ctx *BuildContext) TargetOS() string {
	return ctx.env.targetOS()
}

func (ctx *BuildContext) TargetTriple() string {
	return ctx.env.targetTriple()
}

func (ctx *BuildContext) CC() string       { return ctx.env.cc() }
func (ctx *BuildContext) CXX() string      { return ctx.env.cxx() }
func (ctx *BuildContext) AR() string       { return ctx.env.ar() }
func (ctx *BuildContext) Prefix() string   { return ctx.env.prefix() }
func (ctx *BuildContext) ObjCopy() string  { return ctx.env.objcopy() }
func (ctx *BuildContext) Size() string     { return ctx.env.size() }
func (ctx *BuildContext) ObjDump() string  { return ctx.env.objdump() }
func (ctx *BuildContext) NM() string       { return ctx.env.nm() }
func (ctx *BuildContext) CFlags() string   { return ctx.env.cflags() }
func (ctx *BuildContext) CXXFlags() string { return ctx.env.cxxflags() }
func (ctx *BuildContext) LDFlags() string  { return ctx.env.ldflags() }

func (ctx *BuildContext) GlobalCFlags() []string   { return ctx.env.globalCFlags }
func (ctx *BuildContext) GlobalCxxFlags() []string { return ctx.env.globalCxxFlags }
func (ctx *BuildContext) GlobalLdFlags() []string  { return ctx.env.globalLdFlags }
func (ctx *BuildContext) GlobalLinks() []string    { return ctx.env.globalLinks }

func (ctx *BuildContext) MergedCFlags(extra ...string) string {
	return ctx.env.mergedCFlags(runtime.GOOS, extra...)
}
func (ctx *BuildContext) MergedCxxFlags(extra ...string) string {
	return ctx.env.mergedCxxFlags(runtime.GOOS, extra...)
}
func (ctx *BuildContext) MergedLdFlags(extra ...string) string {
	return ctx.env.mergedLdFlags(runtime.GOOS, extra...)
}

func (ctx *BuildContext) Env() map[string]string {
	return ctx.env.env()
}
func (ctx *BuildContext) Run(name string, args ...string) {
	ctx.env.run(name, args...)
}
func (ctx *BuildContext) RunIn(dir, name string, args ...string) {
	ctx.env.runInDir(dir, name, args...)
}
func (ctx *BuildContext) RunEnv(env map[string]string, name string, args ...string) error {
	return ctx.env.runEnv(env, name, args...)
}
func (ctx *BuildContext) Make(args ...string) error {
	return ctx.env.make(args...)
}
func (ctx *BuildContext) Configure(extraArgs ...string) error {
	return ctx.env.configure(ctx.pkg, extraArgs...)
}
func (ctx *BuildContext) EnsureConfig(srcDir string) bool {
	return ctx.env.ensureConfig(srcDir)
}

func (ctx *BuildContext) SetCMakeBuildDir(dir string) *BuildContext {
	if dir == "" {
		fatalScript(ctx.PackageName(), "SetCMakeBuildDir", "directory must not be empty")
	}
	ctx.env.cmakeBuildDir = dir
	return ctx
}
func (ctx *BuildContext) SetCMakeInstallDir(dir string) *BuildContext {
	if dir == "" {
		fatalScript(ctx.PackageName(), "SetCMakeInstallDir", "directory must not be empty")
	}
	ctx.env.cmakeInstallDir = dir
	return ctx
}
func (ctx *BuildContext) SetCMakeBuildType(config string) *BuildContext {
	if strings.TrimSpace(config) == "" {
		fatalScript(ctx.PackageName(), "SetCMakeBuildType", "build type must not be empty")
	}
	ctx.env.cmakeConfig = config
	return ctx
}
func (ctx *BuildContext) CMakeBuildDir() string {
	return ctx.env.cmakeBuildDirPath()
}
func (ctx *BuildContext) CMakeInstallDir() string {
	return ctx.env.cmakeInstallDirPath()
}
func (ctx *BuildContext) CMakeGlobalFlagsArgs() []string {
	return ctx.env.cmakeGlobalFlagsArgs(runtime.GOOS)
}
func (ctx *BuildContext) CMakeConfigure(extraArgs ...string) {
	ctx.env.cfgVals = ctx.cfgVals
	ctx.env.cmakeConfigure(ctx.pkg, extraArgs...)
}
func (ctx *BuildContext) CMakeBuild(extraArgs ...string) {
	ctx.env.cfgVals = ctx.cfgVals
	ctx.env.cmakeBuild(ctx.pkg, extraArgs...)
}
func (ctx *BuildContext) CMakeInstall(extraArgs ...string) {
	ctx.env.cfgVals = ctx.cfgVals
	ctx.env.cmakeInstall(ctx.pkg, extraArgs...)
}

func (ctx *BuildContext) ScriptModuleDir(modulePath string) string {
	return ctx.requirePkg("ScriptModuleDir").ScriptModuleDir(modulePath)
}
func (ctx *BuildContext) ScriptModulePackage(modulePath, relPkg string) string {
	return ctx.requirePkg("ScriptModulePackage").ScriptModulePackage(modulePath, relPkg)
}

func (ctx *BuildContext) setPackage(pkg *Package) *BuildContext {
	ctx.pkg = pkg
	if pkg != nil && ctx.env.pkgName == "" {
		ctx.env.pkgName = pkg.FullName()
	}
	return ctx
}

func (ctx *BuildContext) SetProvidedLinkerScript(path string) *BuildContext {
	if ctx.providedLinkerScript != "" {
		fatalScript(ctx.PackageName(), "SetProvidedLinkerScript", "linker script already set to %s", ctx.providedLinkerScript)
	}
	ctx.providedLinkerScript = path
	return ctx
}

func (ctx *BuildContext) hostExecutedHelperStages() int {
	return ctx.env.executedHelperStages
}

func (ctx *BuildContext) setDepOutputFunc(fn func(string) string) *BuildContext {
	ctx.depOutputFunc = fn
	return ctx
}

func (ctx *BuildContext) setTargetOutputResolver(fn func(caller *Target, ref, name string) (string, error)) *BuildContext {
	ctx.targetOutputResolver = fn
	return ctx
}

func (ctx *BuildContext) setTargetMetaResolver(fn func(ref, key string) (any, bool, error)) *BuildContext {
	ctx.targetMetaResolver = fn
	return ctx
}

func (ctx *BuildContext) setDepSrcDirFunc(fn func(string) string) *BuildContext {
	ctx.depSrcDirFunc = fn
	return ctx
}

func (ctx *BuildContext) setDepPackageDirFunc(fn func(string) string) *BuildContext {
	ctx.depPackageDirFunc = fn
	return ctx
}

func (ctx *BuildContext) DepOutput(depRef string) string {
	if ctx.depOutputFunc == nil {
		fatalScript(ctx.PackageName(), "DepOutput", "not available")
	}
	return ctx.depOutputFunc(depRef)
}

func (ctx *BuildContext) TargetOutput(ref string, name ...string) string {
	if len(name) > 1 {
		fatalScript(ctx.PackageName(), "TargetOutput", "expected at most 1 output name, got %d", len(name))
	}
	outName := ""
	if len(name) == 1 {
		outName = name[0]
	}
	if ctx.targetOutputResolver == nil {
		fatalScript(ctx.PackageName(), "TargetOutput", "not available")
	}
	out, err := ctx.targetOutputResolver(nil, ref, outName)
	if err != nil {
		fatalScript(ctx.PackageName(), "TargetOutput", "%w", err)
	}
	return out
}

func (ctx *BuildContext) TargetMeta(ref, key string) (any, bool) {
	if ctx.targetMetaResolver == nil {
		fatalScript(ctx.PackageName(), "TargetMeta", "not available")
	}
	val, ok, err := ctx.targetMetaResolver(ref, key)
	if err != nil {
		fatalScript(ctx.PackageName(), "TargetMeta", "%w", err)
	}
	return val, ok
}

func (ctx *BuildContext) TargetMetaBool(ref, key string) bool {
	val, ok := ctx.TargetMeta(ref, key)
	if !ok {
		return false
	}
	b, isBool := val.(bool)
	if !isBool {
		fatalScript(ctx.PackageName(), "TargetMetaBool", "metadata key %q on %q is %T, expected bool", key, ref, val)
	}
	return b
}

func (ctx *BuildContext) TargetMetaString(ref, key string) string {
	val, ok := ctx.TargetMeta(ref, key)
	if !ok {
		return ""
	}
	s, isStr := val.(string)
	if !isStr {
		fatalScript(ctx.PackageName(), "TargetMetaString", "metadata key %q on %q is %T, expected string", key, ref, val)
	}
	return s
}

func (ctx *BuildContext) TargetMetaInt(ref, key string) int {
	val, ok := ctx.TargetMeta(ref, key)
	if !ok {
		return 0
	}
	i, isInt := val.(int)
	if !isInt {
		fatalScript(ctx.PackageName(), "TargetMetaInt", "metadata key %q on %q is %T, expected int", key, ref, val)
	}
	return i
}

func (ctx *BuildContext) DepBuildDir(depRef string) string {
	if ctx.depBuildDirFunc != nil {
		return ctx.depBuildDirFunc(depRef)
	}
	out := ctx.DepOutput(depRef)
	if out == "" {
		return ""
	}
	return filepath.Dir(out)
}

func (ctx *BuildContext) DepSrcDir(depRef string) string {
	if ctx.depSrcDirFunc == nil {
		fatalScript(ctx.PackageName(), "DepSrcDir", "not available")
	}
	return ctx.depSrcDirFunc(depRef)
}

func (ctx *BuildContext) DepPackageDir(depRef string) string {
	if ctx.depPackageDirFunc == nil {
		fatalScript(ctx.PackageName(), "DepPackageDir", "not available")
	}
	return ctx.depPackageDirFunc(depRef)
}

func (ctx *BuildContext) GenerateConfigHeader() *BuildContext {
	ctx.genConfigHeader = true
	return ctx
}

func (ctx *BuildContext) GenerateConfigDefines() *BuildContext {
	ctx.genConfigDefines = true
	return ctx
}

func (ctx *BuildContext) ImportConfig(pkgNames ...string) *BuildContext {
	ctx.importConfigs = append(ctx.importConfigs, pkgNames...)
	return ctx
}

func (ctx *BuildContext) SyncConfigDefines(pkgNames ...string) *BuildContext {
	ctx.genConfigDefines = true
	ctx.importConfigs = append(ctx.importConfigs, pkgNames...)
	return ctx
}

func (ctx *BuildContext) GenConfigHeader() bool   { return ctx.genConfigHeader }
func (ctx *BuildContext) GenConfigDefines() bool  { return ctx.genConfigDefines }
func (ctx *BuildContext) ImportConfigs() []string { return ctx.importConfigs }

func (ctx *BuildContext) Exec(name string, args ...string) {
	vlog.Info("  %s %s", name, strings.Join(args, " "))
	if ctx.env.tc != nil || ctx.env.buildContext != nil {
		if err := ctx.env.runIn("", nil, name, args...); err != nil {
			fatalScript(ctx.PackageName(), "Exec", "%v", err)
		}
		return
	}
	if err := exec.RunToStdout("", name, args...); err != nil {
		fatalScript(ctx.PackageName(), "Exec", "%v", err)
	}
}

func (ctx *BuildContext) BuildPath(elem ...string) string {
	return ctx.env.buildPath(elem...)
}

func (ctx *BuildContext) WriteBuildFile(relPath string, content any) string {
	var data []byte
	switch v := content.(type) {
	case string:
		data = []byte(v)
	case []byte:
		data = append([]byte(nil), v...)
	default:
		fatalScript(ctx.PackageName(), "WriteBuildFile", "unsupported content type %T (expected string or []byte)", content)
	}
	return ctx.generateFile("WriteBuildFile", relPath, func() ([]byte, error) {
		return data, nil
	})
}

func (ctx *BuildContext) GenerateFile(relPath string, fn func() ([]byte, error)) string {
	return ctx.generateFile("GenerateFile", relPath, fn)
}

func (ctx *BuildContext) generateFile(op, relPath string, fn func() ([]byte, error)) string {
	cleaned := cleanBuildRelPath(ctx.PackageName(), op, relPath)
	if fn == nil {
		fatalScript(ctx.PackageName(), op, "generator callback must not be nil")
	}
	if ctx.declaringBuild {
		ctx.generators = append(ctx.generators, buildGenerator{
			relPath: cleaned,
			run:     fn,
		})
		return ctx.BuildPath(cleaned)
	}
	if ctx.env.dirs.BuildDir == "" {
		fatalScript(ctx.PackageName(), op, "build directory is not set")
	}
	data, err := fn()
	if err != nil {
		fatalScript(ctx.PackageName(), op, "%v", err)
	}
	outPath := filepath.Join(ctx.env.dirs.BuildDir, cleaned)
	if err := writeFileIfChanged(outPath, data, ctx.onGenWrite); err != nil {
		fatalScript(ctx.PackageName(), op, "%v", err)
	}
	return outPath
}

func (ctx *BuildContext) Generate(fn func() error) *BuildContext {
	if fn == nil {
		fatalScript(ctx.PackageName(), "Generate", "generator callback must not be nil")
	}
	if ctx.declaringBuild {
		ctx.generators = append(ctx.generators, buildGenerator{
			exec: fn,
		})
		return ctx
	}
	if err := fn(); err != nil {
		fatalScript(ctx.PackageName(), "Generate", "%v", err)
	}
	return ctx
}

func (ctx *BuildContext) hostHasGenerators() bool {
	return len(ctx.generators) > 0
}

func (ctx *BuildContext) hostGeneratedFiles() []string {
	var files []string
	for _, g := range ctx.generators {
		if g.relPath != "" {
			files = append(files, g.relPath)
		}
	}
	return files
}

func (ctx *BuildContext) hostRunGenerators(sourceDir, buildDir string, onWrite func(string)) (err error) {
	if len(ctx.generators) == 0 {
		return nil
	}
	if buildDir == "" {
		buildDir = ctx.env.dirs.BuildDir
	}
	if buildDir == "" {
		return fmt.Errorf("package %s: build directory is not set", ctx.PackageName())
	}
	if sourceDir == "" {
		sourceDir = ctx.env.dirs.SourceDir
	}
	prevBuildDir := ctx.env.dirs.BuildDir
	prevOnWrite := ctx.onGenWrite
	ctx.env.dirs.BuildDir = buildDir
	ctx.onGenWrite = onWrite
	defer func() {
		ctx.env.dirs.BuildDir = prevBuildDir
		ctx.onGenWrite = prevOnWrite
		if r := recover(); r != nil {
			err = normalizeScriptPanic(ctx.PackageName(), r)
		}
	}()
	execInDir(sourceDir, func() {
		for _, g := range ctx.generators {
			if g.exec != nil {
				if runErr := g.exec(); runErr != nil {
					fatalScript(ctx.PackageName(), "Generate", "%v", runErr)
				}
				continue
			}
			data, runErr := g.run()
			if runErr != nil {
				fatalScript(ctx.PackageName(), "GenerateFile", "%v (%s)", runErr, g.relPath)
			}
			outPath := filepath.Join(buildDir, g.relPath)
			if writeErr := writeFileIfChanged(outPath, data, onWrite); writeErr != nil {
				fatalScript(ctx.PackageName(), "GenerateFile", "%v", writeErr)
			}
		}
	})
	return err
}

func cleanBuildRelPath(pkgName, op, relPath string) string {
	if strings.TrimSpace(relPath) == "" {
		fatalScript(pkgName, op, "relative path must not be empty")
	}
	if filepath.IsAbs(relPath) {
		fatalScript(pkgName, op, "path must be relative to build directory: %s", relPath)
	}
	cleaned := filepath.Clean(filepath.FromSlash(relPath))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		fatalScript(pkgName, op, "path escapes build directory: %s", relPath)
	}
	return cleaned
}

func writeFileIfChanged(outPath string, data []byte, onWrite func(string)) error {
	if existing, err := os.ReadFile(outPath); err == nil && bytes.Equal(existing, data) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0755); err != nil {
		return fmt.Errorf("create directory for %s: %w", outPath, err)
	}
	if err := os.WriteFile(outPath, data, 0644); err != nil {
		return fmt.Errorf("write %s: %w", outPath, err)
	}
	if onWrite != nil {
		onWrite(outPath)
	}
	return nil
}

type InstallContext struct {
	ConfigAccessor
	*InstallItemHolder
	pkgBase
	pkg       *Package
	env       runtimeEnv
	prefix    string
	prefixSet bool
}

func NewInstallContext(pkgName string, cfgVals map[string]any) *InstallContext {
	ctx := &InstallContext{
		ConfigAccessor:    NewConfigAccessor(cfgVals, nil),
		InstallItemHolder: &InstallItemHolder{},
		pkgBase:           pkgBase{pkgName: pkgName},
		env:               runtimeEnv{pkgName: pkgName, cfgVals: cfgVals},
	}
	ctx.setStrictOwner(pkgName)
	ctx.ConfigAccessor.lockOptionDeclaration()
	return ctx
}

func (ctx *InstallContext) setPackage(pkg *Package) *InstallContext {
	ctx.pkg = pkg
	return ctx
}

func (ctx *InstallContext) Prefix() string  { return ctx.prefix }
func (ctx *InstallContext) PrefixSet() bool { return ctx.prefixSet }

func (ctx *InstallContext) SetPrefix(prefix string) *InstallContext {
	ctx.prefix = prefix
	ctx.prefixSet = true
	return ctx
}

func (ctx *InstallContext) RecipeDir() string {
	return ctx.env.recipeDir(ctx.pkg)
}

func (ctx *InstallContext) SourceDir() string {
	return ctx.env.sourceDir(ctx.pkg)
}

func (ctx *InstallContext) BuildDir() string {
	return ctx.env.dirs.BuildDir
}

func (ctx *InstallContext) InstallDir() string {
	return ctx.env.dirs.InstallDir
}

func (ctx *InstallContext) Toolchain() *toolchain.Toolchain {
	return ctx.env.toolchainFor("Toolchain")
}

func (ctx *InstallContext) TargetOS() string {
	return ctx.env.targetOS()
}

func (ctx *InstallContext) TargetTriple() string {
	return ctx.env.targetTriple()
}

func (ctx *InstallContext) ScriptModuleDir(modulePath string) string {
	if ctx.pkg == nil {
		fatalScript(ctx.PackageName(), "ScriptModuleDir", "no package associated with context")
	}
	return ctx.pkg.ScriptModuleDir(modulePath)
}

func (ctx *InstallContext) ScriptModulePackage(modulePath, relPkg string) string {
	if ctx.pkg == nil {
		fatalScript(ctx.PackageName(), "ScriptModulePackage", "no package associated with context")
	}
	return ctx.pkg.ScriptModulePackage(modulePath, relPkg)
}

type CleanContext struct {
	ConfigAccessor
	pkgBase
	pkg *Package
	env runtimeEnv
}

func NewCleanContext(pkgName string, cfgVals map[string]any) *CleanContext {
	ctx := &CleanContext{
		ConfigAccessor: NewConfigAccessor(cfgVals, nil),
		pkgBase:        pkgBase{pkgName: pkgName},
		env:            runtimeEnv{pkgName: pkgName, cfgVals: cfgVals},
	}
	ctx.setStrictOwner(pkgName)
	ctx.ConfigAccessor.lockOptionDeclaration()
	return ctx
}

func (ctx *CleanContext) setPackage(pkg *Package) *CleanContext {
	ctx.pkg = pkg
	return ctx
}

func (ctx *CleanContext) RecipeDir() string  { return ctx.env.recipeDir(ctx.pkg) }
func (ctx *CleanContext) SourceDir() string  { return ctx.env.sourceDir(ctx.pkg) }
func (ctx *CleanContext) BuildDir() string   { return ctx.env.dirs.BuildDir }
func (ctx *CleanContext) InstallDir() string { return ctx.env.dirs.InstallDir }

func (ctx *CleanContext) Toolchain() *toolchain.Toolchain {
	return ctx.env.toolchainFor("Toolchain")
}

func (ctx *CleanContext) TargetOS() string {
	return ctx.env.targetOS()
}

func (ctx *CleanContext) TargetTriple() string {
	return ctx.env.targetTriple()
}

func (ctx *CleanContext) ScriptModuleDir(modulePath string) string {
	if ctx.pkg == nil {
		fatalScript(ctx.PackageName(), "ScriptModuleDir", "no package associated with context")
	}
	return ctx.pkg.ScriptModuleDir(modulePath)
}

func (ctx *CleanContext) ScriptModulePackage(modulePath, relPkg string) string {
	if ctx.pkg == nil {
		fatalScript(ctx.PackageName(), "ScriptModulePackage", "no package associated with context")
	}
	return ctx.pkg.ScriptModulePackage(modulePath, relPkg)
}

func (ctx *CleanContext) Run(name string, args ...string) {
	ctx.env.run(name, args...)
}

func (ctx *CleanContext) RunIn(dir, name string, args ...string) {
	ctx.env.runInDir(dir, name, args...)
}

func (ctx *CleanContext) RunEnv(env map[string]string, name string, args ...string) error {
	return ctx.env.runEnv(env, name, args...)
}

func (ctx *CleanContext) Make(args ...string) error {
	return ctx.env.make(args...)
}
