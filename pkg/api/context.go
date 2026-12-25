package api

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/internal/scriptwatch"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func setOnceString(pkgName, op, label string, dst *string, value string) {
	if *dst != "" {
		fatalScript(pkgName, op, "%s already set to %s", label, *dst)
	}
	*dst = value
}

func newLockedConfigAccessor(pkgName string, cfgVals map[string]any, options map[string]*Option) ConfigAccessor {
	acc := NewConfigAccessor(cfgVals, options)
	acc.setStrictOwner(pkgName)
	acc.lockOptionDeclaration()
	return acc
}

type pkgBase struct {
	pkgName string
	pkg     *Package
}

func (b *pkgBase) PackageName() string {
	return b.pkgName
}

func (b *pkgBase) packageFor(op string) *Package {
	if b.pkg == nil {
		fatalScript(b.pkgName, op, "no package associated with context")
	}
	return b.pkg
}

func (b *pkgBase) ScriptModuleDir(modulePath string) string {
	return b.packageFor("ScriptModuleDir").ScriptModuleDir(modulePath)
}

func (b *pkgBase) ScriptModulePackage(modulePath, relPkg string) string {
	return b.packageFor("ScriptModulePackage").ScriptModulePackage(modulePath, relPkg)
}

type runtimeBase struct {
	pkgBase
	env runtimeEnv
}

func newRuntimeBase(pkgName string, cfgVals map[string]any) runtimeBase {
	return runtimeBase{
		pkgBase: pkgBase{pkgName: pkgName},
		env:     newRuntimeEnv(pkgName, cfgVals),
	}
}

func (b *runtimeBase) RecipeDir() string {
	return b.env.recipeDir(b.pkg)
}

func (b *runtimeBase) SourceDir() string {
	return b.env.sourceDir(b.pkg)
}

func (b *runtimeBase) Toolchain() *toolchain.Toolchain {
	return b.env.toolchainFor("Toolchain")
}

func (b *runtimeBase) TargetOS() string {
	return b.env.targetOS()
}

func (b *runtimeBase) TargetTriple() string {
	return b.env.targetTriple()
}

type dirRuntimeBase struct {
	runtimeBase
}

func (b *dirRuntimeBase) BuildDir() string {
	return b.env.dirs.BuildDir
}

func (b *dirRuntimeBase) InstallDir() string {
	return b.env.dirs.InstallDir
}

type execRuntimeBase struct {
	dirRuntimeBase
}

func (b *execRuntimeBase) Run(name string, args ...string) {
	b.env.run(name, args...)
}

func (b *execRuntimeBase) RunIn(dir, name string, args ...string) {
	b.env.runInDir(dir, name, args...)
}

func (b *execRuntimeBase) RunEnv(env map[string]string, name string, args ...string) error {
	return b.env.runEnv(env, name, args...)
}

func (b *execRuntimeBase) Make(args ...string) error {
	return b.env.make(args...)
}

type ConfigContext struct {
	ConfigAccessor
	recipeDir string
	pkgBase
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
	rejectRules             []BindRejectRule
	unitRequires            []BindUnitRequire
	toolchains              *toolchain.Manager
}

func NewConfigContext(pkgName string) *ConfigContext {
	return NewConfigContextWithPackage(pkgName, nil)
}

func NewConfigContextWithPackage(pkgName string, pkg *Package) *ConfigContext {
	ctx := &ConfigContext{
		ConfigAccessor: NewConfigAccessor(nil, nil),
		pkgBase:        pkgBase{pkgName: pkgName, pkg: pkg},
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

func (ctx *ConfigContext) RejectIf(c Condition, reason string) *ConfigContext {
	if ctx.applyPhase {
		fatalScript(ctx.PackageName(), "RejectIf", "cannot call RejectIf inside OnApply; declare it in OnConfig")
	}
	if c.op == "" {
		fatalScript(ctx.PackageName(), "RejectIf", "uninitialized condition")
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		fatalScript(ctx.PackageName(), "RejectIf", "reason must not be empty")
	}
	ctx.rejectRules = append(ctx.rejectRules, BindRejectRule{Condition: cloneCondition(c), Reason: reason})
	return ctx
}

func (ctx *ConfigContext) declareUnitRequire(op string, c Condition, units ...string) *ConfigContext {
	if ctx.applyPhase {
		fatalScript(ctx.PackageName(), op, "cannot call %s inside OnApply; declare it in OnConfig", op)
	}
	if len(units) == 0 {
		fatalScript(ctx.PackageName(), op, "at least one build unit name is required")
	}
	clean := make([]string, 0, len(units))
	for _, raw := range units {
		u := strings.TrimSpace(raw)
		if u == "" {
			fatalScript(ctx.PackageName(), op, "build unit name must not be empty")
		}
		if !slices.Contains(clean, u) {
			clean = append(clean, u)
		}
	}
	ctx.unitRequires = append(ctx.unitRequires, BindUnitRequire{
		Condition: cloneCondition(c),
		Units:     clean,
	})
	return ctx
}

func (ctx *ConfigContext) RequireUnit(units ...string) *ConfigContext {
	return ctx.declareUnitRequire("RequireUnit", Condition{}, units...)
}

func (ctx *ConfigContext) RequireUnitIf(c Condition, units ...string) *ConfigContext {
	if c.op == "" {
		fatalScript(ctx.PackageName(), "RequireUnitIf", "uninitialized condition")
	}
	return ctx.declareUnitRequire("RequireUnitIf", c, units...)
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
	ctx.packageFor("SetDefaultVisibilityHidden")
	ctx.defaultVisibilityHidden = true
	return ctx
}

func (ctx *ConfigContext) SetChipProfile(profile ChipProfile) *ConfigContext {
	ctx.packageFor("SetChipProfile")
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
	ctx.packageFor("SetHostPackage")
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
	setOnceString(ctx.PackageName(), "SetProvidedLinkerScript", "linker script", &ctx.providedLinkerScript, path)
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
	k := &KConfigEntry{name: name, owner: ctx.PackageName(), recipeDir: ctx.RecipeDir(), scriptScope: ctx.pkg.scriptScope}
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
	mgr := ctx.toolchains
	if mgr == nil {
		mgr = toolchain.GetManager()
	}
	tcs, err := mgr.ListToolchains()
	if err != nil {
		fatalScript(ctx.PackageName(), "Toolchains", "%v", err)
	}
	return slices.Sorted(maps.Keys(tcs))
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
	if ctx.recipeDir != "" {
		return ctx.recipeDir
	}
	if ctx.pkg == nil {
		return ""
	}
	return ctx.pkg.RecipeDir()
}

type DepOptionDefault struct {
	Dep    string
	Option string
	Value  any
}

type DepConfigContext struct {
	ConfigAccessor
	runtimeBase
	defaults       []DepOptionDefault
	optionExists   func(depPkg, option string) (bool, error)
	optionExplicit func(depPkg, option string) (bool, error)
	requireUnit    func(unit string) error
}

func NewDepConfigContext(pkgName, sourceDir string, cfgVals map[string]any, options map[string]*Option) *DepConfigContext {
	ctx := &DepConfigContext{
		ConfigAccessor: newLockedConfigAccessor(pkgName, cfgVals, options),
		runtimeBase:    newRuntimeBase(pkgName, nil),
	}
	ctx.env.dirs = PkgDirs{SourceDir: sourceDir}
	return ctx
}

func (ctx *DepConfigContext) setPackage(pkg *Package) *DepConfigContext {
	ctx.pkg = pkg
	return ctx
}

func (ctx *DepConfigContext) validateDepOption(op, depPkg, option string) (string, string) {
	depPkg = strings.TrimSpace(depPkg)
	option = strings.TrimSpace(option)
	if depPkg == "" {
		fatalScript(ctx.PackageName(), op, "dependency package name must not be empty")
	}
	if strings.HasPrefix(depPkg, "@") {
		unitPart, pkgPart, ok := strings.Cut(depPkg[1:], ":")
		if !ok || strings.TrimSpace(unitPart) == "" || strings.TrimSpace(pkgPart) == "" {
			fatalScript(ctx.PackageName(), op, "invalid cross-unit package reference %q (expected @<unit>:<package>)", depPkg)
		}
		depPkg = "@" + strings.TrimSpace(unitPart) + ":" + strings.TrimSpace(pkgPart)
	}
	if option == "" || strings.Contains(option, "/") {
		fatalScript(ctx.PackageName(), op, "invalid dependency option name %q (must not be empty or contain '/')", option)
	}
	return depPkg, option
}

func (ctx *DepConfigContext) RequireUnit(units ...string) *DepConfigContext {
	for _, raw := range units {
		u := strings.TrimSpace(raw)
		if u == "" {
			fatalScript(ctx.PackageName(), "RequireUnit", "build unit name must not be empty")
		}
		if ctx.requireUnit == nil {
			fatalScript(ctx.PackageName(), "RequireUnit", "RequireUnit is only valid in multi-unit configurations")
		}
		if err := ctx.requireUnit(u); err != nil {
			fatalScript(ctx.PackageName(), "RequireUnit", "%v", err)
		}
	}
	return ctx
}

func (ctx *DepConfigContext) queryDepOption(op, unconfiguredMsg, depPkg, option string, fn func(string, string) (bool, error)) bool {
	depPkg, option = ctx.validateDepOption(op, depPkg, option)
	if fn == nil {
		fatalScript(ctx.PackageName(), op, "%s", unconfiguredMsg)
	}
	res, err := fn(depPkg, option)
	if err != nil {
		fatalScript(ctx.PackageName(), op, "%v", err)
	}
	return res
}

func (ctx *DepConfigContext) HasOption(depPkg, option string) bool {
	return ctx.queryDepOption("HasOption", "dependency option lookup is not configured", depPkg, option, ctx.optionExists)
}

func (ctx *DepConfigContext) IsExplicit(depPkg, option string) bool {
	return ctx.queryDepOption("IsExplicit", "dependency option explicit lookup is not configured", depPkg, option, ctx.optionExplicit)
}

func (ctx *DepConfigContext) SetDefault(depPkg, option string, val any) *DepConfigContext {
	depPkg, option = ctx.validateDepOption("SetDefault", depPkg, option)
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
	execRuntimeBase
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
	outputBindings       []outputBinding
	generators           []buildGenerator
	onGenWrite           func(string)
	providedLinkerScript string
}

func NewBuildContext(pkgName string, cfgVals map[string]any) *BuildContext {
	ctx := &BuildContext{
		ConfigAccessor:    newLockedConfigAccessor(pkgName, cfgVals, nil),
		TargetRegistry:    newOwnedTargetRegistry(pkgName),
		InstallItemHolder: &InstallItemHolder{ownerPkg: pkgName},
		execRuntimeBase:   execRuntimeBase{dirRuntimeBase{newRuntimeBase(pkgName, cfgVals)}},
		kconfigs:          make(map[string]*KConfigResult),
	}
	ctx.TargetRegistry.ownerCtx = ctx
	return ctx
}

func (ctx *BuildContext) KConfigResult(name string) (*KConfigResult, bool) {
	result, ok := ctx.kconfigs[name]
	return result, ok
}

func (ctx *BuildContext) ActiveProfile() string { return ctx.env.activeProfile }

func (ctx *BuildContext) ProjectRoot() string { return ctx.env.projectRoot }

func (ctx *BuildContext) OptionSource(name string) string {
	if ctx.env.optionSource == nil {
		return ""
	}
	return ctx.env.optionSource(strings.TrimSpace(name))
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

func (ctx *BuildContext) CC() string     { return ctx.env.validateHostCToolchain("CC").Tools.CC }
func (ctx *BuildContext) CXX() string    { return ctx.env.validateHostCToolchain("CXX").Tools.CXX }
func (ctx *BuildContext) AR() string     { return ctx.env.validateHostCToolchain("AR").Tools.AR }
func (ctx *BuildContext) Prefix() string { return ctx.env.toolchainFor("Prefix").Prefix }
func (ctx *BuildContext) ObjCopy() string {
	return ctx.env.validateHostCToolchain("ObjCopy").Tools.OBJCOPY
}
func (ctx *BuildContext) Size() string { return ctx.env.validateHostCToolchain("Size").Tools.SIZE }
func (ctx *BuildContext) ObjDump() string {
	return ctx.env.validateHostCToolchain("ObjDump").Tools.OBJDUMP
}
func (ctx *BuildContext) NM() string       { return ctx.env.validateHostCToolchain("NM").Tools.NM }
func (ctx *BuildContext) CFlags() string   { return ctx.env.cflags() }
func (ctx *BuildContext) CXXFlags() string { return ctx.env.cxxflags() }
func (ctx *BuildContext) LDFlags() string  { return ctx.env.ldflags() }

func (ctx *BuildContext) GlobalCFlags() []string {
	return append([]string(nil), ctx.env.globalCFlags...)
}
func (ctx *BuildContext) GlobalCxxFlags() []string {
	return append([]string(nil), ctx.env.globalCxxFlags...)
}
func (ctx *BuildContext) GlobalLdFlags() []string {
	return append([]string(nil), ctx.env.globalLdFlags...)
}
func (ctx *BuildContext) GlobalLinks() []string {
	return append([]string(nil), ctx.env.globalLinks...)
}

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
func (ctx *BuildContext) Configure(extraArgs ...string) error {
	return ctx.env.configure(ctx.pkg, extraArgs...)
}
func (ctx *BuildContext) EnsureConfig(srcDir string) bool {
	return ctx.env.ensureConfig(srcDir)
}

func (ctx *BuildContext) setCMakeNonEmpty(op, label string, dst *string, val string, trim bool) *BuildContext {
	check := val
	if trim {
		check = strings.TrimSpace(check)
	}
	if check == "" {
		fatalScript(ctx.PackageName(), op, "%s must not be empty", label)
	}
	*dst = val
	return ctx
}

func (ctx *BuildContext) SetCMakeBuildDir(dir string) *BuildContext {
	return ctx.setCMakeNonEmpty("SetCMakeBuildDir", "directory", &ctx.env.cmakeBuildDir, dir, false)
}
func (ctx *BuildContext) SetCMakeInstallDir(dir string) *BuildContext {
	return ctx.setCMakeNonEmpty("SetCMakeInstallDir", "directory", &ctx.env.cmakeInstallDir, dir, false)
}
func (ctx *BuildContext) SetCMakeBuildType(config string) *BuildContext {
	return ctx.setCMakeNonEmpty("SetCMakeBuildType", "build type", &ctx.env.cmakeConfig, config, true)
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
	ctx.env.cmakeConfigure(ctx.pkg, extraArgs...)
}
func (ctx *BuildContext) CMakeBuild(extraArgs ...string) {
	ctx.env.runCMakeStage(ctx.pkg, false, extraArgs...)
}
func (ctx *BuildContext) CMakeInstall(extraArgs ...string) {
	ctx.env.runCMakeStage(ctx.pkg, true, extraArgs...)
}

func (ctx *BuildContext) setPackage(pkg *Package) *BuildContext {
	ctx.pkg = pkg
	if pkg != nil && ctx.env.pkgName == "" {
		ctx.env.pkgName = pkg.FullName()
	}
	return ctx
}

func (ctx *BuildContext) SetProvidedLinkerScript(path string) *BuildContext {
	setOnceString(ctx.PackageName(), "SetProvidedLinkerScript", "linker script", &ctx.providedLinkerScript, path)
	return ctx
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

func (ctx *BuildContext) setDepPackageDirFunc(fn func(string) string) *BuildContext {
	ctx.depPackageDirFunc = fn
	return ctx
}

func (ctx *BuildContext) callDepLookup(op string, fn func(string) string, depRef string) string {
	if fn == nil {
		fatalScript(ctx.PackageName(), op, "not available")
	}
	return fn(depRef)
}

func (ctx *BuildContext) DepOutput(depRef string) string {
	return ctx.callDepLookup("DepOutput", ctx.depOutputFunc, depRef)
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

func targetMetaAs[T any](ctx *BuildContext, op, wantType, ref, key string) T {
	var zero T
	val, ok := ctx.TargetMeta(ref, key)
	if !ok {
		return zero
	}
	typed, ok := val.(T)
	if !ok {
		fatalScript(ctx.PackageName(), op, "metadata key %q on %q is %T, expected %s", key, ref, val, wantType)
	}
	return typed
}

func (ctx *BuildContext) TargetMetaBool(ref, key string) bool {
	return targetMetaAs[bool](ctx, "TargetMetaBool", "bool", ref, key)
}

func (ctx *BuildContext) TargetMetaString(ref, key string) string {
	return targetMetaAs[string](ctx, "TargetMetaString", "string", ref, key)
}

func (ctx *BuildContext) TargetMetaInt(ref, key string) int {
	return targetMetaAs[int](ctx, "TargetMetaInt", "int", ref, key)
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
	return ctx.callDepLookup("DepSrcDir", ctx.depSrcDirFunc, depRef)
}

func (ctx *BuildContext) DepPackageDir(depRef string) string {
	return ctx.callDepLookup("DepPackageDir", ctx.depPackageDirFunc, depRef)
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
	ctx.env.requireExecution("Exec")
	vlog.Info("  %s %s", name, strings.Join(args, " "))
	dir := ctx.env.sourceDir(ctx.pkg)
	if ctx.env.tc != nil || ctx.env.buildContext != nil {
		if err := ctx.env.runIn(dir, nil, name, args...); err != nil {
			fatalScript(ctx.PackageName(), "Exec", "%v", err)
		}
		return
	}
	if err := exec.RunToStdout(dir, name, args...); err != nil {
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
	ctx.env.requireInitialized(op)
	cleaned := cleanBuildRelPath(ctx.PackageName(), op, relPath)
	if fn == nil {
		fatalScript(ctx.PackageName(), op, "generator callback must not be nil")
	}
	if ctx.env.declaringBuild {
		ctx.generators = append(ctx.generators, buildGenerator{
			relPath: cleaned,
			run:     fn,
		})
		return ctx.BuildPath(cleaned)
	}
	ctx.env.requireExecution(op)
	if ctx.env.dirs.BuildDir == "" {
		fatalScript(ctx.PackageName(), op, "build directory is not set")
	}
	var data []byte
	var err error
	scriptwatch.Run(func() { data, err = fn() })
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
	ctx.env.requireInitialized("Generate")
	if fn == nil {
		fatalScript(ctx.PackageName(), "Generate", "generator callback must not be nil")
	}
	if ctx.env.declaringBuild {
		ctx.generators = append(ctx.generators, buildGenerator{
			exec: fn,
		})
		return ctx
	}
	ctx.env.requireExecution("Generate")
	var err error
	scriptwatch.Run(func() { err = fn() })
	if err != nil {
		fatalScript(ctx.PackageName(), "Generate", "%v", err)
	}
	return ctx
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
	if ctx.env.readOnlyScripts {
		return fmt.Errorf("package %s: generators cannot run during read-only inspection", ctx.PackageName())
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
	execInDir(ctx.PackageName(), sourceDir, nil, func() {
		for _, g := range ctx.generators {
			var data []byte
			scriptwatch.Run(func() {
				if g.exec != nil {
					if runErr := g.exec(); runErr != nil {
						fatalScript(ctx.PackageName(), "Generate", "%v", runErr)
					}
					return
				}
				var runErr error
				data, runErr = g.run()
				if runErr != nil {
					fatalScript(ctx.PackageName(), "GenerateFile", "%v (%s)", runErr, g.relPath)
				}
			})
			if g.exec != nil {
				continue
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
	dirRuntimeBase
	prefix    string
	prefixSet bool
}

func NewInstallContext(pkgName string, cfgVals map[string]any) *InstallContext {
	return &InstallContext{
		ConfigAccessor:    newLockedConfigAccessor(pkgName, cfgVals, nil),
		InstallItemHolder: &InstallItemHolder{ownerPkg: pkgName},
		dirRuntimeBase:    dirRuntimeBase{newRuntimeBase(pkgName, cfgVals)},
	}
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

type CleanContext struct {
	ConfigAccessor
	execRuntimeBase
}

func NewCleanContext(pkgName string, cfgVals map[string]any) *CleanContext {
	return &CleanContext{
		ConfigAccessor:  newLockedConfigAccessor(pkgName, cfgVals, nil),
		execRuntimeBase: execRuntimeBase{dirRuntimeBase{newRuntimeBase(pkgName, cfgVals)}},
	}
}

func (ctx *CleanContext) setPackage(pkg *Package) *CleanContext {
	ctx.pkg = pkg
	return ctx
}
