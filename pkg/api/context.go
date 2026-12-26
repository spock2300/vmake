package api

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spock2300/vmake/internal/scriptwatch"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func setOnceString(pkgName, op, label string, dst *string, value string) {
	if *dst != "" {
		fatalScript(pkgName, op, "%s already set to %s", label, *dst)
	}
	*dst = value
}

func newLockedConfigReader(pkgName string, cfgVals map[string]any, options map[string]*Option) configReader {
	acc := newConfigReader(cfgVals, options)
	acc.setStrictOwner(pkgName)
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

func joinRequiredBasePath(pkgName, op, emptyMsg, base string, elem ...string) string {
	if base == "" {
		fatalScript(pkgName, op, "%s", emptyMsg)
	}
	if len(elem) == 0 {
		return base
	}
	return filepath.Join(append([]string{base}, elem...)...)
}

func (b *runtimeBase) RecipeDir() string {
	return b.env.recipeDir(b.pkg)
}

func (b *runtimeBase) RecipePath(elem ...string) string {
	return joinRequiredBasePath(b.pkgName, "RecipePath", "recipe directory is not available", b.RecipeDir(), elem...)
}

func (b *runtimeBase) SourceDir() string {
	return b.env.sourceDir(b.pkg)
}

func (b *runtimeBase) SourcePath(elem ...string) string {
	return joinRequiredBasePath(b.pkgName, "SourcePath", "source directory is not available", b.SourceDir(), elem...)
}

func (b *runtimeBase) toolchainName() string {
	if b.env.compilerIndependent || b.env.tc == nil {
		return ""
	}
	return b.env.tc.Name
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

func (b *dirRuntimeBase) BuildPath(elem ...string) string {
	return b.env.buildPath(elem...)
}

type execRuntimeBase struct {
	dirRuntimeBase
}

func (b *execRuntimeBase) ToolchainName() string {
	return b.toolchainName()
}

func (b *execRuntimeBase) Cmd(name string, args ...string) *Cmd {
	b.env.requireInitialized("Cmd")
	return newCmd(&b.env, name, args...)
}

func (b *execRuntimeBase) Run(name string, args ...string) {
	b.env.run(name, args...)
}

func (b *execRuntimeBase) Make(args ...string) {
	if err := b.env.make(args...); err != nil {
		fatalScript(b.pkgName, "Make", "%v", err)
	}
}

type ConfigContext struct {
	options   map[string]*Option
	recipeDir string
	pkgBase
	addGlobalCFlags         func(...string)
	addGlobalCxxFlags       func(...string)
	addGlobalLdFlags        func(...string)
	addGlobalLinks          func(...string)
	defaultVisibilityHidden bool
	chipProfile             ChipProfile
	chipProfileSet          bool
	hostPackage             bool
	hostPackageSet          bool
	compilerIndependent     *bool
	kconfigEntries          []*KConfigEntry
	rejectRules             []BindRejectRule
	unitRequires            []BindUnitRequire
	flagRules               []BindGlobalFlagRule
	visibilityRules         []BindVisibilityRule
	activeCond              Condition
	inWhen                  bool
	toolchains              *toolchain.Manager
}

func NewConfigContext(pkgName string) *ConfigContext {
	return NewConfigContextWithPackage(pkgName, nil)
}

func NewConfigContextWithPackage(pkgName string, pkg *Package) *ConfigContext {
	return &ConfigContext{
		options: make(map[string]*Option),
		pkgBase: pkgBase{pkgName: pkgName, pkg: pkg},
	}
}

func (ctx *ConfigContext) composeActiveCondition(c Condition) Condition {
	switch {
	case ctx.activeCond.op == "":
		return cloneCondition(c)
	case c.op == "":
		return cloneCondition(ctx.activeCond)
	default:
		return All(ctx.activeCond, c)
	}
}

func (ctx *ConfigContext) requireTopLevelConfig(op string) {
	if ctx.inWhen {
		fatalScript(ctx.PackageName(), op, "cannot call %s inside When; declare it at top-level OnConfig", op)
	}
}

func (ctx *ConfigContext) When(c Condition, fn func(ctx *ConfigContext)) *ConfigContext {
	if c.op == "" {
		fatalScript(ctx.PackageName(), "When", "uninitialized condition")
	}
	c.requireLocalOptions(ctx.PackageName(), "When")
	if fn == nil {
		fatalScript(ctx.PackageName(), "When", "callback must not be nil")
	}
	prevCond, prevInWhen := ctx.activeCond, ctx.inWhen
	ctx.activeCond = ctx.composeActiveCondition(c)
	ctx.inWhen = true
	defer func() {
		ctx.activeCond = prevCond
		ctx.inWhen = prevInWhen
	}()
	fn(ctx)
	return ctx
}

func (ctx *ConfigContext) RejectIf(c Condition, reason string) *ConfigContext {
	if c.op == "" {
		fatalScript(ctx.PackageName(), "RejectIf", "uninitialized condition")
	}
	c.requireLocalOptions(ctx.PackageName(), "RejectIf")
	reason = strings.TrimSpace(reason)
	if reason == "" {
		fatalScript(ctx.PackageName(), "RejectIf", "reason must not be empty")
	}
	ctx.rejectRules = append(ctx.rejectRules, BindRejectRule{Condition: ctx.composeActiveCondition(c), Reason: reason})
	return ctx
}

func (ctx *ConfigContext) RequireUnit(units ...string) *ConfigContext {
	if len(units) == 0 {
		fatalScript(ctx.PackageName(), "RequireUnit", "at least one build unit name is required")
	}
	clean := make([]string, 0, len(units))
	for _, raw := range units {
		u := strings.TrimSpace(raw)
		if u == "" {
			fatalScript(ctx.PackageName(), "RequireUnit", "build unit name must not be empty")
		}
		if !slices.Contains(clean, u) {
			clean = append(clean, u)
		}
	}
	ctx.unitRequires = append(ctx.unitRequires, BindUnitRequire{
		Condition: cloneCondition(ctx.activeCond),
		Units:     clean,
	})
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

func (ctx *ConfigContext) recordGlobalFlagRule(kind BindGlobalFlagKind, strs []string, direct func(...string)) *ConfigContext {
	if len(strs) == 0 {
		return ctx
	}
	ctx.flagRules = append(ctx.flagRules, BindGlobalFlagRule{
		Condition: cloneCondition(ctx.activeCond),
		Kind:      kind,
		Values:    append([]string(nil), strs...),
	})
	if ctx.activeCond.op == "" && direct != nil {
		direct(strs...)
	}
	return ctx
}

func (ctx *ConfigContext) AddGlobalCFlags(flags ...string) *ConfigContext {
	return ctx.recordGlobalFlagRule(BindGlobalFlagC, filterNonEmpty(flags), ctx.addGlobalCFlags)
}

func (ctx *ConfigContext) AddGlobalCxxFlags(flags ...string) *ConfigContext {
	return ctx.recordGlobalFlagRule(BindGlobalFlagCxx, filterNonEmpty(flags), ctx.addGlobalCxxFlags)
}

func (ctx *ConfigContext) AddGlobalLdFlags(flags ...string) *ConfigContext {
	return ctx.recordGlobalFlagRule(BindGlobalFlagLd, filterNonEmpty(flags), ctx.addGlobalLdFlags)
}

func (ctx *ConfigContext) AddGlobalLinks(links ...string) *ConfigContext {
	return ctx.recordGlobalFlagRule(BindGlobalFlagLinks, filterNonEmpty(links), ctx.addGlobalLinks)
}

func (ctx *ConfigContext) AddGlobalDefines(defines ...string) *ConfigContext {
	strs := filterNonEmpty(defines)
	if len(strs) == 0 {
		return ctx
	}
	flags := make([]string, len(strs))
	for i, d := range strs {
		if strings.HasPrefix(d, "-D") {
			flags[i] = d
		} else {
			flags[i] = "-D" + d
		}
	}
	ctx.AddGlobalCFlags(flags...)
	ctx.AddGlobalCxxFlags(flags...)
	return ctx
}

func (ctx *ConfigContext) SetDefaultVisibilityHidden() *ConfigContext {
	ctx.packageFor("SetDefaultVisibilityHidden")
	ctx.visibilityRules = append(ctx.visibilityRules, BindVisibilityRule{
		Condition: cloneCondition(ctx.activeCond),
	})
	if ctx.activeCond.op == "" {
		ctx.defaultVisibilityHidden = true
	}
	return ctx
}

func (ctx *ConfigContext) SetChipProfile(profile ChipProfile) *ConfigContext {
	ctx.requireTopLevelConfig("SetChipProfile")
	ctx.packageFor("SetChipProfile")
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
	ctx.requireTopLevelConfig("SetCompilerIndependent")
	if ctx.compilerIndependent == nil {
		fatalScript(ctx.PackageName(), "SetCompilerIndependent", "declare compiler independence in OnConfig only")
	}
	*ctx.compilerIndependent = v
	return ctx
}

func (ctx *ConfigContext) SetHostPackage(v bool) *ConfigContext {
	ctx.requireTopLevelConfig("SetHostPackage")
	ctx.packageFor("SetHostPackage")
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

func (ctx *ConfigContext) KConfig(name string) *KConfigEntry {
	ctx.requireTopLevelConfig("KConfig")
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

func (ctx *ConfigContext) Option(name string) *Option {
	ctx.requireTopLevelConfig("Option")
	if ctx.options == nil {
		ctx.options = make(map[string]*Option)
	}
	return declareOptionInMap(ctx.PackageName(), ctx.options, name)
}

func (ctx *ConfigContext) LookupOption(name string) (*Option, bool) {
	opt, ok := ctx.options[strings.TrimSpace(name)]
	return opt, ok && opt != nil
}

func (ctx *ConfigContext) GlobalOption(name string) *Option {
	ctx.requireTopLevelConfig("GlobalOption")
	if ctx.hostPackage {
		fatalScript(ctx.PackageName(), "GlobalOption", "host package cannot declare GlobalOption %q", name)
	}
	opt := ctx.Option(name)
	opt.isGlobal = true
	return opt
}

func (ctx *ConfigContext) ToolchainOption() *Option {
	ctx.requireTopLevelConfig("ToolchainOption")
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

func (ctx *ConfigContext) RecipePath(elem ...string) string {
	return joinRequiredBasePath(ctx.PackageName(), "RecipePath", "recipe directory is not set", ctx.RecipeDir(), elem...)
}

type DepOptionDefault struct {
	Dep    string
	Option string
	Value  any
}

type DepConfigContext struct {
	configReader
	runtimeBase
	defaults       []DepOptionDefault
	optionExists   func(depPkg, option string) (bool, error)
	optionExplicit func(depPkg, option string) (bool, error)
	requireUnit    func(unit string) error
}

func NewDepConfigContext(pkgName, sourceDir string, cfgVals map[string]any, options map[string]*Option) *DepConfigContext {
	ctx := &DepConfigContext{
		configReader: newLockedConfigReader(pkgName, cfgVals, options),
		runtimeBase:  newRuntimeBase(pkgName, nil),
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

func (ctx *DepConfigContext) defaultsList() []DepOptionDefault {
	return append([]DepOptionDefault(nil), ctx.defaults...)
}

type BuildContext struct {
	configReader
	*targetRegistry
	*installItemHolder
	runtimeBase
	frozen                 bool
	genConfigHeader        bool
	genConfigDefines       bool
	importConfigs          []string
	targetOutputResolver   func(caller *Target, ref, name string) (string, error)
	targetMetaResolver     func(ref, key string) (any, bool, error)
	depSourceDirFunc       func(depRef string) string
	lookupDepSourceDirFunc func(depRef string) (string, bool)
	kconfigs               map[string]*KConfigResult
	warnings               []string
	outputBindings         []outputBinding
	generators             []buildGenerator
	onGenWrite             func(string)
}

func NewBuildContext(pkgName string, cfgVals map[string]any) *BuildContext {
	ctx := &BuildContext{
		configReader:      newLockedConfigReader(pkgName, cfgVals, nil),
		targetRegistry:    newOwnedTargetRegistry(pkgName),
		installItemHolder: &installItemHolder{ownerPkg: pkgName},
		runtimeBase:       newRuntimeBase(pkgName, cfgVals),
		kconfigs:          make(map[string]*KConfigResult),
	}
	ctx.targetRegistry.ownerCtx = ctx
	ctx.installItemHolder.ownerCtx = ctx
	return ctx
}

func (ctx *BuildContext) freeze() {
	if ctx != nil {
		ctx.frozen = true
	}
}

func (ctx *BuildContext) requireMutable(op string) {
	if ctx != nil && ctx.frozen {
		fatalScript(ctx.PackageName(), op, "BuildContext is frozen after OnBuild returns; declare targets and build settings inside OnBuild")
	}
}

func (ctx *BuildContext) ToolchainName() string {
	return ctx.toolchainName()
}

func (ctx *BuildContext) BuildPath(elem ...string) string {
	return ctx.env.buildPath(elem...)
}

func (ctx *BuildContext) SetDefaultFlags(cflags, cxxflags, ldflags []string) *BuildContext {
	ctx.requireMutable("SetDefaultFlags")
	ctx.targetRegistry.SetDefaultFlags(cflags, cxxflags, ldflags)
	return ctx
}

func (ctx *BuildContext) AddInstalls(src, dest string) *BuildContext {
	ctx.installItemHolder.addInstalls(src, dest)
	return ctx
}

func (ctx *BuildContext) SetInstallFilter(filter func(path string, isTargetOutput bool) bool) *BuildContext {
	ctx.installItemHolder.setInstallFilter(filter)
	return ctx
}

func (ctx *BuildContext) KConfigResult(name string) (*KConfigResult, bool) {
	result, ok := ctx.kconfigs[name]
	return result, ok
}

func (ctx *BuildContext) ProjectRoot() string { return ctx.env.projectRoot }

func (ctx *BuildContext) OptionSource(name string) string {
	if ctx.env.optionSource == nil {
		return ""
	}
	return ctx.env.optionSource(strings.TrimSpace(name))
}

func (ctx *BuildContext) Warn(format string, args ...any) *BuildContext {
	ctx.requireMutable("Warn")
	msg := format
	if len(args) > 0 {
		msg = fmt.Sprintf(format, args...)
	}
	if msg != "" {
		ctx.warnings = append(ctx.warnings, msg)
	}
	return ctx
}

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

func (ctx *BuildContext) setCMakeNonEmpty(op, label string, dst *string, val string, trim bool) *BuildContext {
	ctx.requireMutable(op)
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
func (ctx *BuildContext) SetStagingDir(dir string) *BuildContext {
	return ctx.setCMakeNonEmpty("SetStagingDir", "directory", &ctx.env.stagingDir, dir, false)
}
func (ctx *BuildContext) SetCMakeBuildType(config string) *BuildContext {
	return ctx.setCMakeNonEmpty("SetCMakeBuildType", "build type", &ctx.env.cmakeConfig, config, true)
}
func (ctx *BuildContext) CMakeBuildDir() string {
	return ctx.env.cmakeBuildDirPath()
}
func (ctx *BuildContext) StagingDir() string {
	return ctx.env.stagingDirPath()
}
func (ctx *BuildContext) StagingPath(elem ...string) string {
	return ctx.env.stagingPath(elem...)
}

func (ctx *BuildContext) setPackage(pkg *Package) *BuildContext {
	ctx.pkg = pkg
	if pkg != nil && ctx.env.pkgName == "" {
		ctx.env.pkgName = pkg.fullName()
	}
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

func (ctx *BuildContext) DepSourceDir(depRef string) string {
	if ctx.depSourceDirFunc == nil {
		fatalScript(ctx.PackageName(), "DepSourceDir", "not available")
	}
	return ctx.depSourceDirFunc(depRef)
}

func (ctx *BuildContext) LookupDepSourceDir(depRef string) (string, bool) {
	if strings.TrimSpace(depRef) == "" {
		fatalScript(ctx.PackageName(), "LookupDepSourceDir", "dependency package reference must not be empty")
	}
	if ctx.lookupDepSourceDirFunc == nil {
		fatalScript(ctx.PackageName(), "LookupDepSourceDir", "not available")
	}
	return ctx.lookupDepSourceDirFunc(depRef)
}

func (ctx *BuildContext) GenerateConfigHeader(importPkgs ...string) *BuildContext {
	ctx.requireMutable("GenerateConfigHeader")
	ctx.genConfigHeader = true
	if len(importPkgs) > 0 {
		ctx.importConfigs = append(ctx.importConfigs, filterNonEmpty(importPkgs)...)
	}
	return ctx
}

func (ctx *BuildContext) GenerateConfigDefines(importPkgs ...string) *BuildContext {
	ctx.requireMutable("GenerateConfigDefines")
	ctx.genConfigDefines = true
	if len(importPkgs) > 0 {
		ctx.importConfigs = append(ctx.importConfigs, filterNonEmpty(importPkgs)...)
	}
	return ctx
}

func (ctx *BuildContext) WriteBuildFile(relPath string, content any) string {
	ctx.requireMutable("WriteBuildFile")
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
	ctx.requireMutable("GenerateFile")
	return ctx.generateFile("GenerateFile", relPath, fn)
}

func (ctx *BuildContext) generateFile(op, relPath string, fn func() ([]byte, error)) string {
	ctx.requireMutable(op)
	ctx.env.requireInitialized(op)
	if !ctx.env.declaringBuild {
		fatalScript(ctx.PackageName(), op, "cannot call %s outside OnBuild", op)
	}
	cleaned := cleanBuildRelPath(ctx.PackageName(), op, relPath)
	if fn == nil {
		fatalScript(ctx.PackageName(), op, "generator callback must not be nil")
	}
	ctx.generators = append(ctx.generators, buildGenerator{
		relPath: cleaned,
		run:     fn,
	})
	return ctx.BuildPath(cleaned)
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
				var runErr error
				data, runErr = g.run()
				if runErr != nil {
					fatalScript(ctx.PackageName(), "GenerateFile", "%v (%s)", runErr, g.relPath)
				}
			})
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

type CleanContext struct {
	configReader
	execRuntimeBase
}

func NewCleanContext(pkgName string, cfgVals map[string]any) *CleanContext {
	return &CleanContext{
		configReader:    newLockedConfigReader(pkgName, cfgVals, nil),
		execRuntimeBase: execRuntimeBase{dirRuntimeBase{newRuntimeBase(pkgName, cfgVals)}},
	}
}

func (ctx *CleanContext) setPackage(pkg *Package) *CleanContext {
	ctx.pkg = pkg
	return ctx
}
