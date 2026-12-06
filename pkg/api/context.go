package api

import (
	"fmt"
	"path/filepath"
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
	pkg               *Package
	addGlobalCFlags   func(...string)
	addGlobalCxxFlags func(...string)
	addGlobalLdFlags  func(...string)
	addGlobalLinks    func(...string)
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
	ctx.pkg.defaultVisibilityHidden = true
	return ctx
}

func (ctx *ConfigContext) SetChipProfile(profile ChipProfile) *ConfigContext {
	if ctx.pkg == nil {
		fatalScript(ctx.PackageName(), "SetChipProfile", "no package associated with context")
	}
	ctx.pkg.SetChipProfile(profile)
	return ctx
}

func (ctx *ConfigContext) SetHostPackage(v bool) *ConfigContext {
	if ctx.pkg == nil {
		fatalScript(ctx.PackageName(), "SetHostPackage", "no package associated with context")
	}
	if v {
		for _, opt := range ctx.options {
			if opt != nil && opt.IsGlobal() {
				fatalScript(ctx.PackageName(), "SetHostPackage", "host package cannot declare GlobalOption %q", opt.Name())
			}
		}
	}
	ctx.pkg.setHostPackage(v)
	return ctx
}

func (ctx *ConfigContext) SetProvidedLinkerScript(path string) *ConfigContext {
	if ctx.pkg != nil {
		ctx.pkg.SetProvidedLinkerScript(path)
	}
	return ctx
}

func (ctx *ConfigContext) KConfig(name string) *KConfigEntry {
	if ctx.pkg != nil {
		return ctx.pkg.AddKConfig(name)
	}
	fatalScript(ctx.PackageName(), "KConfig", "no package associated with context (name=%s)", name)
	return nil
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
	if ctx.pkg != nil && ctx.pkg.IsHostPackage() {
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
	pkg          *Package
	sourceDir    string
	defaults     []DepOptionDefault
	optionExists func(depPkg, option string) (bool, error)
}

func NewDepConfigContext(pkgName, sourceDir string, cfgVals map[string]any, options map[string]*Option) *DepConfigContext {
	ctx := &DepConfigContext{
		ConfigAccessor: NewConfigAccessor(cfgVals, options),
		pkgBase:        pkgBase{pkgName: pkgName},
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

func (ctx *DepConfigContext) RecipeDir() string {
	if ctx.pkg != nil {
		if dir := ctx.pkg.RecipeDir(); dir != "" {
			return dir
		}
	}
	return ctx.sourceDir
}

func (ctx *DepConfigContext) SourceDir() string {
	if ctx.pkg != nil {
		if dir := ctx.pkg.SrcDir(); dir != "" {
			return dir
		}
	}
	return ctx.sourceDir
}

func (ctx *DepConfigContext) Toolchain() *toolchain.Toolchain {
	if ctx.pkg == nil {
		return nil
	}
	return ctx.pkg.tc
}

func (ctx *DepConfigContext) TargetOS() string {
	if ctx.pkg == nil {
		return ""
	}
	return ctx.pkg.TargetOS()
}

func (ctx *DepConfigContext) TargetTriple() string {
	if ctx.pkg == nil {
		return ""
	}
	return ctx.pkg.TargetTriple()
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
	pkg               *Package
	genConfigHeader   bool
	genConfigDefines  bool
	importConfigs        []string
	depOutputFunc        func(depRef string) string
	depBuildDirFunc      func(depRef string) string
	targetOutputResolver func(ref, name string) (string, error)
	activeOutputTarget   *Target
	depSrcDirFunc        func(depRef string) string
	depPackageDirFunc    func(depRef string) string
	dryRun               bool
	kconfigs             map[string]*KConfigResult
	warnings             []string
}

func NewBuildContext(pkgName string, cfgVals map[string]any) *BuildContext {
	ctx := &BuildContext{
		ConfigAccessor:    NewConfigAccessor(cfgVals, nil),
		TargetRegistry:    newOwnedTargetRegistry(pkgName),
		InstallItemHolder: &InstallItemHolder{},
		pkgBase:           pkgBase{pkgName: pkgName},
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

func (ctx *BuildContext) SetDryRun(v bool) *BuildContext {
	ctx.dryRun = v
	return ctx
}

func (ctx *BuildContext) DryRun() bool {
	return ctx.dryRun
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
	if ctx.pkg == nil {
		return ""
	}
	return ctx.pkg.RecipeDir()
}

func (ctx *BuildContext) SourceDir() string {
	if ctx.pkg == nil {
		return ""
	}
	return ctx.pkg.SrcDir()
}

func (ctx *BuildContext) BuildDir() string {
	if ctx.pkg == nil {
		return ""
	}
	return ctx.pkg.BuildDir()
}

func (ctx *BuildContext) InstallDir() string {
	if ctx.pkg == nil {
		return ""
	}
	return ctx.pkg.InstallDir()
}

func (ctx *BuildContext) Toolchain() *toolchain.Toolchain {
	if ctx.pkg == nil {
		return nil
	}
	return ctx.pkg.tc
}

func (ctx *BuildContext) TargetOS() string {
	if ctx.pkg == nil {
		return ""
	}
	return ctx.pkg.TargetOS()
}

func (ctx *BuildContext) TargetTriple() string {
	if ctx.pkg == nil {
		return ""
	}
	return ctx.pkg.TargetTriple()
}

func (ctx *BuildContext) CC() string       { return ctx.requirePkg("CC").CC() }
func (ctx *BuildContext) CXX() string      { return ctx.requirePkg("CXX").CXX() }
func (ctx *BuildContext) AR() string       { return ctx.requirePkg("AR").AR() }
func (ctx *BuildContext) Prefix() string   { return ctx.requirePkg("Prefix").Prefix() }
func (ctx *BuildContext) ObjCopy() string  { return ctx.requirePkg("ObjCopy").ObjCopy() }
func (ctx *BuildContext) Size() string     { return ctx.requirePkg("Size").Size() }
func (ctx *BuildContext) ObjDump() string  { return ctx.requirePkg("ObjDump").ObjDump() }
func (ctx *BuildContext) NM() string       { return ctx.requirePkg("NM").NM() }
func (ctx *BuildContext) CFlags() string   { return ctx.requirePkg("CFlags").CFlags() }
func (ctx *BuildContext) CXXFlags() string { return ctx.requirePkg("CXXFlags").CXXFlags() }
func (ctx *BuildContext) LDFlags() string  { return ctx.requirePkg("LDFlags").LDFlags() }

func (ctx *BuildContext) GlobalCFlags() []string   { return ctx.requirePkg("GlobalCFlags").GlobalCFlags() }
func (ctx *BuildContext) GlobalCxxFlags() []string { return ctx.requirePkg("GlobalCxxFlags").GlobalCxxFlags() }
func (ctx *BuildContext) GlobalLdFlags() []string  { return ctx.requirePkg("GlobalLdFlags").GlobalLdFlags() }
func (ctx *BuildContext) GlobalLinks() []string    { return ctx.requirePkg("GlobalLinks").GlobalLinks() }

func (ctx *BuildContext) MergedCFlags(extra ...string) string {
	return ctx.requirePkg("MergedCFlags").MergedCFlags(extra...)
}
func (ctx *BuildContext) MergedCxxFlags(extra ...string) string {
	return ctx.requirePkg("MergedCxxFlags").MergedCxxFlags(extra...)
}
func (ctx *BuildContext) MergedLdFlags(extra ...string) string {
	return ctx.requirePkg("MergedLdFlags").MergedLdFlags(extra...)
}

func (ctx *BuildContext) Env() map[string]string {
	return ctx.requirePkg("Env").Env()
}
func (ctx *BuildContext) Run(name string, args ...string) {
	ctx.requirePkg("Run").Run(name, args...)
}
func (ctx *BuildContext) RunIn(dir, name string, args ...string) {
	ctx.requirePkg("RunIn").RunIn(dir, name, args...)
}
func (ctx *BuildContext) RunEnv(env map[string]string, name string, args ...string) error {
	return ctx.requirePkg("RunEnv").RunEnv(env, name, args...)
}
func (ctx *BuildContext) Make(args ...string) error {
	return ctx.requirePkg("Make").Make(args...)
}
func (ctx *BuildContext) Configure(extraArgs ...string) error {
	return ctx.requirePkg("Configure").Configure(extraArgs...)
}
func (ctx *BuildContext) EnsureConfig(srcDir string) bool {
	return ctx.requirePkg("EnsureConfig").EnsureConfig(srcDir)
}

func (ctx *BuildContext) SetCMakeBuildDir(dir string) *BuildContext {
	ctx.requirePkg("SetCMakeBuildDir").SetCMakeBuildDir(dir)
	return ctx
}
func (ctx *BuildContext) SetCMakeInstallDir(dir string) *BuildContext {
	ctx.requirePkg("SetCMakeInstallDir").SetCMakeInstallDir(dir)
	return ctx
}
func (ctx *BuildContext) SetCMakeBuildType(config string) *BuildContext {
	ctx.requirePkg("SetCMakeBuildType").SetCMakeBuildType(config)
	return ctx
}
func (ctx *BuildContext) CMakeBuildDir() string {
	return ctx.requirePkg("CMakeBuildDir").CMakeBuildDir()
}
func (ctx *BuildContext) CMakeInstallDir() string {
	return ctx.requirePkg("CMakeInstallDir").CMakeInstallDir()
}
func (ctx *BuildContext) CMakeGlobalFlagsArgs() []string {
	return ctx.requirePkg("CMakeGlobalFlagsArgs").CMakeGlobalFlagsArgs()
}
func (ctx *BuildContext) CMakeConfigure(extraArgs ...string) {
	ctx.requirePkg("CMakeConfigure").CMakeConfigure(extraArgs...)
}
func (ctx *BuildContext) CMakeBuild(extraArgs ...string) {
	ctx.requirePkg("CMakeBuild").CMakeBuild(extraArgs...)
}
func (ctx *BuildContext) CMakeInstall(extraArgs ...string) {
	ctx.requirePkg("CMakeInstall").CMakeInstall(extraArgs...)
}

func (ctx *BuildContext) ScriptModuleDir(modulePath string) string {
	return ctx.requirePkg("ScriptModuleDir").ScriptModuleDir(modulePath)
}
func (ctx *BuildContext) ScriptModulePackage(modulePath, relPkg string) string {
	return ctx.requirePkg("ScriptModulePackage").ScriptModulePackage(modulePath, relPkg)
}

func (ctx *BuildContext) setPackage(pkg *Package) *BuildContext {
	ctx.pkg = pkg
	return ctx
}

func (ctx *BuildContext) SetProvidedLinkerScript(path string) *BuildContext {
	if ctx.pkg != nil {
		ctx.pkg.SetProvidedLinkerScript(path)
	}
	return ctx
}

func (ctx *BuildContext) hostExecutedHelperStages() int {
	if ctx.pkg == nil {
		return 0
	}
	return ctx.pkg.hostExecutedHelperStages()
}

func (ctx *BuildContext) setDepOutputFunc(fn func(string) string) *BuildContext {
	ctx.depOutputFunc = fn
	return ctx
}

func (ctx *BuildContext) setTargetOutputResolver(fn func(ref, name string) (string, error)) *BuildContext {
	ctx.targetOutputResolver = fn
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
	if ctx.dryRun {
		return ""
	}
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
	out, err := ctx.targetOutputResolver(ref, outName)
	if err != nil {
		fatalScript(ctx.PackageName(), "TargetOutput", "%v", err)
	}
	return out
}

func (ctx *BuildContext) DepBuildDir(depRef string) string {
	if ctx.dryRun {
		return ""
	}
	if ctx.depBuildDirFunc != nil {
		return ctx.depBuildDirFunc(depRef)
	}
	out := ctx.DepOutput(depRef)
	if out == "" {
		return ""
	}
	return filepath.Dir(out)
}

// DepSrcDir returns the dependency package's upstream source directory
// (Package.SrcDir). It is the same root used by the dependency's own build
// script, so generators can read its checked-out sources without assuming a
// shared directory layout. The reference accepts "<package>" or
// "<package>:<target>"; a missing package or target yields an empty string.
func (ctx *BuildContext) DepSrcDir(depRef string) string {
	if ctx.dryRun {
		return ""
	}
	if ctx.depSrcDirFunc == nil {
		fatalScript(ctx.PackageName(), "DepSrcDir", "not available")
	}
	return ctx.depSrcDirFunc(depRef)
}

func (ctx *BuildContext) DepPackageDir(depRef string) string {
	if ctx.dryRun {
		return ""
	}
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
	if ctx.dryRun {
		return
	}
	vlog.Info("  %s %s", name, strings.Join(args, " "))
	if ctx.pkg != nil {
		if err := ctx.pkg.runIn("", nil, name, args...); err != nil {
			fatalScript(ctx.PackageName(), "Exec", "%v", err)
		}
		return
	}
	if err := exec.RunToStdout("", name, args...); err != nil {
		fatalScript(ctx.PackageName(), "Exec", "%v", err)
	}
}

func (ctx *BuildContext) BuildPath(elem ...string) string {
	if ctx.pkg != nil {
		return ctx.pkg.BuildPath(elem...)
	}
	if len(elem) == 0 {
		return BuildDirToken
	}
	parts := make([]string, 0, len(elem)+1)
	parts = append(parts, BuildDirToken)
	parts = append(parts, elem...)
	return filepath.Join(parts...)
}

func (ctx *BuildContext) WriteBuildFile(relPath string, content any) string {
	if ctx.pkg == nil {
		fatalScript(ctx.PackageName(), "WriteBuildFile", "no package associated with context")
	}
	return ctx.pkg.WriteBuildFile(relPath, content)
}

func (ctx *BuildContext) GenerateFile(relPath string, fn func() ([]byte, error)) string {
	if ctx.pkg == nil {
		fatalScript(ctx.PackageName(), "GenerateFile", "no package associated with context")
	}
	return ctx.pkg.GenerateFile(relPath, fn)
}

func (ctx *BuildContext) Generate(fn func() error) *BuildContext {
	if ctx.pkg == nil {
		fatalScript(ctx.PackageName(), "Generate", "no package associated with context")
	}
	ctx.pkg.Generate(fn)
	return ctx
}

type InstallContext struct {
	ConfigAccessor
	*InstallItemHolder
	pkgBase
	pkg       *Package
	prefix    string
	prefixSet bool
}

func NewInstallContext(pkgName string, cfgVals map[string]any) *InstallContext {
	ctx := &InstallContext{
		ConfigAccessor:    NewConfigAccessor(cfgVals, nil),
		InstallItemHolder: &InstallItemHolder{},
		pkgBase:           pkgBase{pkgName: pkgName},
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
	if ctx.pkg == nil {
		return ""
	}
	return ctx.pkg.RecipeDir()
}

func (ctx *InstallContext) SourceDir() string {
	if ctx.pkg == nil {
		return ""
	}
	return ctx.pkg.SrcDir()
}

func (ctx *InstallContext) BuildDir() string {
	if ctx.pkg == nil {
		return ""
	}
	return ctx.pkg.BuildDir()
}

func (ctx *InstallContext) InstallDir() string {
	if ctx.pkg == nil {
		return ""
	}
	return ctx.pkg.InstallDir()
}

func (ctx *InstallContext) Toolchain() *toolchain.Toolchain {
	if ctx.pkg == nil {
		return nil
	}
	return ctx.pkg.tc
}

func (ctx *InstallContext) TargetOS() string {
	if ctx.pkg == nil {
		return ""
	}
	return ctx.pkg.TargetOS()
}

func (ctx *InstallContext) TargetTriple() string {
	if ctx.pkg == nil {
		return ""
	}
	return ctx.pkg.TargetTriple()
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
}

func NewCleanContext(pkgName string, cfgVals map[string]any) *CleanContext {
	ctx := &CleanContext{
		ConfigAccessor: NewConfigAccessor(cfgVals, nil),
		pkgBase:        pkgBase{pkgName: pkgName},
	}
	ctx.setStrictOwner(pkgName)
	ctx.ConfigAccessor.lockOptionDeclaration()
	return ctx
}

func (ctx *CleanContext) setPackage(pkg *Package) *CleanContext {
	ctx.pkg = pkg
	return ctx
}

func (ctx *CleanContext) RecipeDir() string  { return ctx.pkg.RecipeDir() }
func (ctx *CleanContext) SourceDir() string  { return ctx.pkg.SrcDir() }
func (ctx *CleanContext) BuildDir() string   { return ctx.pkg.BuildDir() }
func (ctx *CleanContext) InstallDir() string { return ctx.pkg.InstallDir() }
func (ctx *CleanContext) SrcDir() string     { return ctx.pkg.SrcDir() }

func (ctx *CleanContext) Toolchain() *toolchain.Toolchain {
	if ctx.pkg == nil {
		return nil
	}
	return ctx.pkg.tc
}

func (ctx *CleanContext) TargetOS() string {
	if ctx.pkg == nil {
		return ""
	}
	return ctx.pkg.TargetOS()
}

func (ctx *CleanContext) TargetTriple() string {
	if ctx.pkg == nil {
		return ""
	}
	return ctx.pkg.TargetTriple()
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
	ctx.pkg.Run(name, args...)
}

func (ctx *CleanContext) RunIn(dir, name string, args ...string) {
	ctx.pkg.RunIn(dir, name, args...)
}

func (ctx *CleanContext) RunEnv(env map[string]string, name string, args ...string) error {
	return ctx.pkg.RunEnv(env, name, args...)
}

func (ctx *CleanContext) Make(args ...string) error {
	return ctx.pkg.Make(args...)
}
