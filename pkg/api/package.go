package api

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/spock2300/vmake/internal/buildruntime"
	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type TargetKind string

const (
	TargetBinary TargetKind = "binary"
	TargetStatic TargetKind = "static"
	TargetShared TargetKind = "shared"
	TargetObject TargetKind = "object"
	TargetVoid   TargetKind = "void"
)

// Ext returns the artifact extension for this host, i.e. ExtFor(runtime.GOOS).
func (k TargetKind) Ext() string {
	return k.ExtFor(runtime.GOOS)
}

// ExtFor returns the artifact extension for targetOS. The target OS, not the
// host, decides: vmake cross-compiles from Linux to embedded Linux, so naming
// artifacts after the host would be wrong.
func (k TargetKind) ExtFor(targetOS string) string {
	switch k {
	case TargetBinary:
		if targetOS == "windows" {
			return ".exe"
		}
		return ""
	case TargetStatic:
		return ".a"
	case TargetShared:
		switch targetOS {
		case "windows":
			return ".dll"
		case "darwin":
			return ".dylib"
		default:
			return ".so"
		}
	case TargetObject:
		return ".o"
	default:
		return ""
	}
}

// Prefix returns the artifact prefix for this host, i.e. PrefixFor(runtime.GOOS).
func (k TargetKind) Prefix() string {
	return k.PrefixFor(runtime.GOOS)
}

// PrefixFor returns the artifact prefix for targetOS.
func (k TargetKind) PrefixFor(targetOS string) string {
	switch k {
	case TargetStatic, TargetShared:
		return "lib"
	default:
		return ""
	}
}

// HostExeName returns the host-platform executable filename for name
// (appending ".exe" on Windows).
func HostExeName(name string) string {
	return TargetFilename(TargetBinary, name, runtime.GOOS)
}

// TargetFilename is the single source of truth for artifact file names.
func TargetFilename(kind TargetKind, name, targetOS string) string {
	return kind.PrefixFor(targetOS) + name + kind.ExtFor(targetOS)
}

func (k TargetKind) InstallDir() string {
	switch k {
	case TargetBinary:
		return "bin"
	case TargetStatic, TargetShared:
		return "lib"
	default:
		return ""
	}
}

type OptionType int

const (
	OptionBool OptionType = iota
	OptionString
	OptionInt
	OptionChoice
)

func (t OptionType) String() string {
	switch t {
	case OptionBool:
		return "bool"
	case OptionString:
		return "string"
	case OptionInt:
		return "int"
	case OptionChoice:
		return "choice"
	default:
		return "unknown"
	}
}

type ConfigFunc func(ctx *ConfigContext)
type ConfigureDepsFunc func(ctx *DepConfigContext)
type BuildFunc func(ctx *BuildContext)
type InstallFunc func(ctx *InstallContext)
type CleanFunc func(ctx *CleanContext)
type PackageFunc func(p *Package)

type SourceOrigin int

const (
	SourceLocal SourceOrigin = iota
	SourceRemote
)

type PackageMeta struct {
	repo string
	name string
}

func (m *PackageMeta) FullName() string {
	if m.repo == "" {
		return m.name
	}
	return m.repo + "/" + m.name
}

type PkgDirs struct {
	SourceDir  string
	BuildDir   string
	InstallDir string
}

const BuildDirToken = "$builddir"
const TargetOutputTokenPrefix = "$target_output("

type buildGenerator struct {
	relPath string
	run     func() ([]byte, error)
	exec    func() error
}

type scriptModuleBinding struct {
	containerID string
	dir         string
}

type Package struct {
	PackageMeta
	ConfigAccessor
	gitURLs                       []string
	homepage                      string
	description                   string
	license                       string
	versions                      map[string]string
	submodules                    bool
	requires                      Requires
	baseRequires                  []RequireInfo
	requireFuncs                  []RequireFunc
	configFuncs                   []ConfigFunc
	configureDepsFuncs            []ConfigureDepsFunc
	buildFuncs                    []BuildFunc
	installFuncs                  []InstallFunc
	cleanFuncs                    []CleanFunc
	packageFunc                   PackageFunc
	scriptDir                     string
	srcCodeDir                    string
	dirs                          PkgDirs
	cmakeBuildDir                 string
	cmakeInstallDir               string
	cmakeConfig                   string
	tc                            *toolchain.Toolchain
	platform                      Platform
	globalCFlags                  []string
	globalCxxFlags                []string
	globalLdFlags                 []string
	globalLinks                   []string
	defaultVisibilityHidden       bool
	deps                          map[string]*InstalledPackage
	patches                       []string
	kconfigEntries                []*KConfigEntry
	genConfigHdr                  bool
	importConfigs                 []string
	dryRun                        bool
	declaringBuild                bool
	generators                    []buildGenerator
	onGenWrite                    func(string)
	chipProfile                   ChipProfile
	hostPackage                   bool
	providedLinkerScript          string
	providedLinkerScriptFromBuild bool
	hasBaseConfigSnapshot         bool
	baseDefaultVisibilityHidden   bool
	baseChipProfile               ChipProfile
	baseHostPackage               bool
	baseProvidedLinkerScript      string
	buildRuntime                  *buildruntime.Budget
	buildContext                  context.Context
	executedHelperStages          int
	scriptDigest                  string
	scriptModules                 map[string]scriptModuleBinding
	rebindForUnit                 func(*Package)
}

func NewPackage() *Package {
	return &Package{
		ConfigAccessor: NewConfigAccessor(nil, nil),
		versions:       make(map[string]string),
		requires:       Requires{},
		deps:           make(map[string]*InstalledPackage),
	}
}

func (p *Package) AddRequires(deps ...any) *Package {
	var added Requires
	added.addStrict(p.FullName(), "AddRequires", deps...)
	p.requires.AddInfos(added.Get()...)
	p.baseRequires = append(p.baseRequires, added.Get()...)
	return p
}

func (p *Package) SetProvidedLinkerScript(path string) *Package {
	if p.providedLinkerScript != "" {
		fatalScript(p.FullName(), "SetProvidedLinkerScript", "linker script already set to %s", p.providedLinkerScript)
	}
	p.providedLinkerScript = path
	p.providedLinkerScriptFromBuild = p.declaringBuild
	return p
}

func (p *Package) ProvidedLinkerScript() string {
	return p.providedLinkerScript
}

func (p *Package) OnRequire(fn RequireFunc) *Package {
	p.requireFuncs = append(p.requireFuncs, fn)
	return p
}

func (p *Package) OnConfig(fn ConfigFunc) *Package {
	p.configFuncs = append(p.configFuncs, fn)
	return p
}

func (p *Package) OnConfigureDeps(fn ConfigureDepsFunc) *Package {
	p.configureDepsFuncs = append(p.configureDepsFuncs, fn)
	return p
}

func (p *Package) OnBuild(fn BuildFunc) *Package {
	p.buildFuncs = append(p.buildFuncs, fn)
	return p
}

func (p *Package) OnInstall(fn InstallFunc) *Package {
	p.installFuncs = append(p.installFuncs, fn)
	return p
}

func (p *Package) OnClean(fn CleanFunc) *Package {
	p.cleanFuncs = append(p.cleanFuncs, fn)
	return p
}

func (p *Package) OnPackage(fn PackageFunc) *Package {
	if p.packageFunc != nil {
		fatalScript(p.name, "OnPackage", "already registered (single-slot callback); merge the implementations into one")
	}
	p.packageFunc = fn
	return p
}

func (p *Package) SetGit(urls ...string) *Package {
	p.gitURLs = urls
	return p
}

func (p *Package) SetHomepage(url string) *Package {
	p.homepage = url
	return p
}

func (p *Package) SetDescription(desc string) *Package {
	p.description = desc
	return p
}

func (p *Package) SetLicense(license string) *Package {
	p.license = license
	return p
}

func (p *Package) AddVersion(version, ref string) *Package {
	p.versions[version] = ref
	return p
}

func (p *Package) SetVersions(versions map[string]string) *Package {
	p.versions = versions
	return p
}

func (p *Package) SetSubmodules(v bool) *Package {
	p.submodules = v
	return p
}

func (p *Package) SetRepo(repo string) *Package {
	p.repo = repo
	return p
}

func (p *Package) SetName(name string) *Package {
	p.name = name
	return p
}

func (p *Package) GetVersions() []string {
	versions := make([]string, 0, len(p.versions))
	for v := range p.versions {
		versions = append(versions, v)
	}
	return versions
}

func (p *Package) SelectVersion(constraint string) (string, error) {
	versions := p.GetVersions()
	if len(versions) == 0 {
		return "", fmt.Errorf("no versions available for %s", p.FullName())
	}
	version, ok := MatchVersion(versions, constraint)
	if !ok {
		return "", fmt.Errorf("no version matching %s for %s (available: %v)", constraint, p.FullName(), versions)
	}
	return version, nil
}

func (p *Package) SelectVersionMulti(constraints []string) (string, error) {
	return BindSelectVersion(p.FullName(), p.GetVersions(), constraints)
}

func BindSelectVersion(name string, versions, constraints []string) (string, error) {
	if len(versions) == 0 {
		return "", fmt.Errorf("no versions available for %s", name)
	}

	parsedConstraints := make([]Constraint, 0, len(constraints))
	for _, c := range constraints {
		pc, ok := ParseConstraint(c)
		if !ok {
			return "", fmt.Errorf("invalid constraint '%s' for %s", c, name)
		}
		parsedConstraints = append(parsedConstraints, pc)
	}

	anchors := make([]Version, 0, len(parsedConstraints))
	for _, pc := range parsedConstraints {
		anchors = append(anchors, pc.Version)
	}

	candidates := make([]string, 0, len(versions))
	for _, v := range versions {
		pv, ok := ParseVersion(v)
		if !ok {
			continue
		}
		if matchesAll(pv, parsedConstraints) && prereleaseAllowed(pv, anchors) {
			candidates = append(candidates, v)
		}
	}

	if len(candidates) == 0 {
		return "", fmt.Errorf("no version matching [%s] for %s (available: %v)",
			strings.Join(constraints, ", "), name, versions)
	}

	selected, _ := pickHighest(candidates)
	return selected, nil
}

func matchesAll(v Version, constraints []Constraint) bool {
	for _, c := range constraints {
		if !c.Match(v) {
			return false
		}
	}
	return true
}

func (p *Package) GitURLs() []string                  { return p.gitURLs }
func (p *Package) Homepage() string                   { return p.homepage }
func (p *Package) Description() string                { return p.description }
func (p *Package) License() string                    { return p.license }
func (p *Package) Versions() map[string]string        { return p.versions }
func (p *Package) Submodules() bool                   { return p.submodules }
func (p *Package) GetOptions() map[string]*Option     { return p.options }
func (p *Package) GetRequires() *Requires             { return &p.requires }
func (p *Package) GetRef(version string) string       { return p.versions[version] }
func (p *Package) hostGetRequireFuncs() []RequireFunc { return p.requireFuncs }
func (p *Package) hostHasConfigureDepsFuncs() bool    { return len(p.configureDepsFuncs) > 0 }
func (p *Package) hostHasBuildFuncs() bool            { return len(p.buildFuncs) > 0 }
func (p *Package) hostGetPackageFunc() PackageFunc    { return p.packageFunc }

func normalizeScriptPanic(pkgName string, r any) *BuildScriptError {
	if existing, ok := r.(*BuildScriptError); ok {
		if existing.Package == "" {
			existing.Package = pkgName
		}
		return existing
	}
	return &BuildScriptError{Package: pkgName, Op: "panic", Err: fmt.Errorf("%v", r)}
}

func RunScriptSafe(pkgName string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			panic(normalizeScriptPanic(pkgName, r))
		}
	}()
	fn()
}

func execFuncs[T any](pkgName, dir string, funcs []T, fn func(T)) {
	defer func() {
		if r := recover(); r != nil {
			panic(normalizeScriptPanic(pkgName, r))
		}
	}()
	execInDir(dir, func() {
		for _, f := range funcs {
			fn(f)
		}
	})
}

func (p *Package) hostExecConfigFuncs(dir string, fn func(ConfigFunc)) {
	execFuncs(p.name, dir, p.configFuncs, fn)
	p.hasBaseConfigSnapshot = true
	p.baseDefaultVisibilityHidden = p.defaultVisibilityHidden
	p.baseChipProfile = p.chipProfile
	p.baseHostPackage = p.hostPackage
	p.baseProvidedLinkerScript = p.providedLinkerScript
}

func (p *Package) hostResetApplyState() {
	if !p.hasBaseConfigSnapshot {
		return
	}
	p.defaultVisibilityHidden = p.baseDefaultVisibilityHidden
	p.chipProfile = p.baseChipProfile
	p.hostPackage = p.baseHostPackage
	if !p.providedLinkerScriptFromBuild {
		p.providedLinkerScript = p.baseProvidedLinkerScript
	}
}

func (p *Package) hostExecConfigureDepsFuncs(dir string, fn func(ConfigureDepsFunc)) {
	execFuncs(p.name, dir, p.configureDepsFuncs, fn)
}

func (p *Package) hostExecBuildFuncs(dir string, fn func(BuildFunc)) {
	p.generators = nil
	if p.providedLinkerScriptFromBuild {
		p.providedLinkerScript = ""
		p.providedLinkerScriptFromBuild = false
	}
	p.declaringBuild = true
	defer func() { p.declaringBuild = false }()
	execFuncs(p.name, dir, p.buildFuncs, fn)
}

func (p *Package) hostExecInstallFuncs(dir string, fn func(InstallFunc)) {
	execFuncs(p.name, dir, p.installFuncs, fn)
}

func (p *Package) hostExecCleanFuncs(dir string, fn func(CleanFunc)) {
	execFuncs(p.name, dir, p.cleanFuncs, fn)
}

func (p *Package) hostUpdateRequireContext(cfgVals map[string]any, options map[string]*Option) {
	if len(p.requireFuncs) == 0 && len(p.baseRequires) == 0 {
		return
	}
	ctx := NewRequireContextForConfig(p.name, cfgVals, options, nil)
	ctx.Requires.AddInfos(p.baseRequires...)
	RunScriptSafe(p.name, func() {
		for _, fn := range p.requireFuncs {
			fn(ctx)
		}
	})
	p.requires = Requires{requires: ctx.GetRequires()}
}

func (p *Package) SetDeps(deps map[string]*InstalledPackage) *Package {
	p.deps = deps
	return p
}

func (p *Package) SetDep(name string, pkg *InstalledPackage) *Package {
	if p.deps == nil {
		p.deps = make(map[string]*InstalledPackage)
	}
	p.deps[name] = pkg
	return p
}

func (p *Package) Deps() map[string]*InstalledPackage {
	return p.deps
}

func (p *Package) SetDirs(dirs PkgDirs) *Package {
	p.dirs = dirs
	return p
}

func (p *Package) SetScriptDir(dir string) *Package {
	p.scriptDir = dir
	return p
}

func (p *Package) SetSrcDir(dir string) *Package {
	p.srcCodeDir = dir
	return p
}

func (p *Package) AddPatches(paths ...string) *Package {
	p.patches = append(p.patches, paths...)
	return p
}

func (p *Package) SetPatches(paths ...string) *Package {
	p.patches = paths
	return p
}

func (p *Package) SetCfgVals(vals map[string]any) *Package {
	p.cfgVals = vals
	return p
}

func (p *Package) SetToolchain(tc *toolchain.Toolchain) *Package {
	p.tc = tc
	return p
}

func (p *Package) SetGlobalFlags(cflags, cxxflags, ldflags, links []string) *Package {
	p.globalCFlags = cflags
	p.globalCxxFlags = cxxflags
	p.globalLdFlags = ldflags
	p.globalLinks = links
	return p
}

func (p *Package) GlobalCFlags() []string {
	return p.globalCFlags
}

func (p *Package) GlobalCxxFlags() []string {
	return p.globalCxxFlags
}

func (p *Package) GlobalLdFlags() []string {
	return p.globalLdFlags
}

func (p *Package) GlobalLinks() []string {
	return p.globalLinks
}

func (p *Package) DefaultVisibilityHidden() bool {
	return p.defaultVisibilityHidden
}

func (p *Package) VisibilityFlags() (cflags, cxxflags []string) {
	if !p.defaultVisibilityHidden {
		return nil, nil
	}
	return []string{"-fvisibility=hidden"}, []string{"-fvisibility=hidden", "-fvisibility-inlines-hidden"}
}

func (p *Package) SetDryRun(v bool) *Package {
	p.dryRun = v
	return p
}

func (p *Package) DryRun() bool { return p.dryRun }

func (p *Package) hostExecutedHelperStages() int { return p.executedHelperStages }

func (p *Package) SetChipProfile(profile ChipProfile) *Package {
	profile.Name = strings.TrimSpace(profile.Name)
	profile.PreferredToolchain = strings.TrimSpace(profile.PreferredToolchain)
	profile.TargetOS = strings.TrimSpace(profile.TargetOS)
	profile.TargetTriple = strings.TrimSpace(profile.TargetTriple)
	if profile.Name == "" {
		fatalScript(p.FullName(), "SetChipProfile", "chip name must not be empty")
	}
	if p.hostPackage {
		fatalScript(p.FullName(), "SetChipProfile", "cannot call SetChipProfile on a host package")
	}
	p.chipProfile = profile
	return p
}

func (p *Package) ChipProfile() (ChipProfile, bool) {
	if p.chipProfile.Name == "" {
		return ChipProfile{}, false
	}
	return p.chipProfile, true
}

func (p *Package) setHostPackage(v bool) {
	if v && p.chipProfile.Name != "" {
		fatalScript(p.FullName(), "SetHostPackage", "cannot call SetHostPackage(true) on a package with SetChipProfile")
	}
	p.hostPackage = v
}

func (p *Package) IsHostPackage() bool {
	return p.hostPackage
}

func (p *Package) SetGenConfigHeader(v bool) *Package { p.genConfigHdr = v; return p }
func (p *Package) GenConfigHeader() bool              { return p.genConfigHdr }

func (p *Package) SetImportConfigs(names []string) *Package { p.importConfigs = names; return p }
func (p *Package) ImportConfigs() []string                  { return p.importConfigs }

func (p *Package) ScriptDir() string { return p.scriptDir }

func (p *Package) RecipeDir() string {
	if p.scriptDir != "" {
		return p.scriptDir
	}
	return p.dirs.SourceDir
}

func (p *Package) ScriptModuleDir(modulePath string) string {
	mod, ok := p.lookupScriptModule(modulePath)
	if !ok || mod.dir == "" {
		fatalScript(p.FullName(), "ScriptModuleDir", "script module %q is not mounted in this package", modulePath)
	}
	return mod.dir
}

func (p *Package) ScriptModulePackage(modulePath, relPkg string) string {
	mod, ok := p.lookupScriptModule(modulePath)
	if !ok {
		fatalScript(p.FullName(), "ScriptModulePackage", "script module %q is not mounted in this package", modulePath)
	}
	rel, err := normalizeScriptModuleRelPkg(relPkg)
	if err != nil {
		fatalScript(p.FullName(), "ScriptModulePackage", "%v", err)
	}
	cid := mod.containerID
	if cid == "" || cid == LocalContainerID {
		if rel == "" {
			return LocalContainerID
		}
		return LocalContainerID + rel
	}
	if rel == "" {
		return cid
	}
	return cid + "/" + rel
}

func (p *Package) lookupScriptModule(modulePath string) (scriptModuleBinding, bool) {
	if p == nil || len(p.scriptModules) == 0 {
		return scriptModuleBinding{}, false
	}
	mod, ok := p.scriptModules[strings.TrimSpace(modulePath)]
	return mod, ok
}

func normalizeScriptModuleRelPkg(relPkg string) (string, error) {
	if relPkg == "" || relPkg == "." {
		return "", nil
	}
	if strings.ContainsAny(relPkg, "\\ \t\r\n><=~@:") {
		return "", fmt.Errorf("invalid relative package path %q", relPkg)
	}
	if strings.HasPrefix(relPkg, "/") {
		return "", fmt.Errorf("relative package path %q must not be absolute", relPkg)
	}
	trimmed := strings.TrimSuffix(relPkg, "/")
	if trimmed == "" || trimmed == "." {
		return "", fmt.Errorf("invalid relative package path %q", relPkg)
	}
	if err := validatePathSegments(relPkg, trimmed); err != nil {
		return "", fmt.Errorf("invalid relative package path %q: %w", relPkg, err)
	}
	return trimmed, nil
}
func (p *Package) SrcDir() string {
	if p.srcCodeDir != "" {
		return p.srcCodeDir
	}
	return p.dirs.SourceDir
}
func (p *Package) SrcDirRaw() string    { return p.srcCodeDir }
func (p *Package) SourceDir() string    { return p.dirs.SourceDir }
func (p *Package) BuildDir() string     { return p.dirs.BuildDir }
func (p *Package) InstallDir() string   { return p.dirs.InstallDir }
func (p *Package) GetPatches() []string { return p.patches }

func (p *Package) BuildPath(elem ...string) string {
	base := p.dirs.BuildDir
	if base == "" {
		base = BuildDirToken
	}
	if len(elem) == 0 {
		return base
	}
	parts := make([]string, 0, len(elem)+1)
	parts = append(parts, base)
	parts = append(parts, elem...)
	return filepath.Join(parts...)
}

func (p *Package) WriteBuildFile(relPath string, content any) string {
	var data []byte
	switch v := content.(type) {
	case string:
		data = []byte(v)
	case []byte:
		data = append([]byte(nil), v...)
	default:
		fatalScript(p.FullName(), "WriteBuildFile", "unsupported content type %T (expected string or []byte)", content)
	}
	return p.generateFile("WriteBuildFile", relPath, func() ([]byte, error) {
		return data, nil
	})
}

func (p *Package) GenerateFile(relPath string, fn func() ([]byte, error)) string {
	return p.generateFile("GenerateFile", relPath, fn)
}

func (p *Package) generateFile(op, relPath string, fn func() ([]byte, error)) string {
	cleaned := cleanBuildRelPath(p.FullName(), op, relPath)
	if fn == nil {
		fatalScript(p.FullName(), op, "generator callback must not be nil")
	}
	if p.declaringBuild {
		p.generators = append(p.generators, buildGenerator{
			relPath: cleaned,
			run:     fn,
		})
		return p.BuildPath(cleaned)
	}
	if p.dryRun {
		return p.BuildPath(cleaned)
	}
	if p.dirs.BuildDir == "" {
		fatalScript(p.FullName(), op, "build directory is not set")
	}
	data, err := fn()
	if err != nil {
		fatalScript(p.FullName(), op, "%v", err)
	}
	outPath := filepath.Join(p.dirs.BuildDir, cleaned)
	if err := writeFileIfChanged(outPath, data, p.onGenWrite); err != nil {
		fatalScript(p.FullName(), op, "%v", err)
	}
	return outPath
}

func (p *Package) Generate(fn func() error) *Package {
	if fn == nil {
		fatalScript(p.FullName(), "Generate", "generator callback must not be nil")
	}
	if p.declaringBuild {
		p.generators = append(p.generators, buildGenerator{
			exec: fn,
		})
		return p
	}
	if p.dryRun {
		return p
	}
	if err := fn(); err != nil {
		fatalScript(p.FullName(), "Generate", "%v", err)
	}
	return p
}

func (p *Package) hostHasGenerators() bool {
	return len(p.generators) > 0
}

func (p *Package) hostGeneratedFiles() []string {
	var files []string
	for _, g := range p.generators {
		if g.relPath != "" {
			files = append(files, g.relPath)
		}
	}
	return files
}

func (p *Package) hostRunGenerators(sourceDir, buildDir string, onWrite func(string)) (err error) {
	if len(p.generators) == 0 || p.dryRun {
		return nil
	}
	if buildDir == "" {
		buildDir = p.dirs.BuildDir
	}
	if buildDir == "" {
		return fmt.Errorf("package %s: build directory is not set", p.FullName())
	}
	if sourceDir == "" {
		sourceDir = p.SourceDir()
	}
	prevBuildDir := p.dirs.BuildDir
	prevOnWrite := p.onGenWrite
	p.dirs.BuildDir = buildDir
	p.onGenWrite = onWrite
	defer func() {
		p.dirs.BuildDir = prevBuildDir
		p.onGenWrite = prevOnWrite
		if r := recover(); r != nil {
			err = normalizeScriptPanic(p.name, r)
		}
	}()
	execInDir(sourceDir, func() {
		for _, g := range p.generators {
			if g.exec != nil {
				if runErr := g.exec(); runErr != nil {
					fatalScript(p.FullName(), "Generate", "%v", runErr)
				}
				continue
			}
			data, runErr := g.run()
			if runErr != nil {
				fatalScript(p.FullName(), "GenerateFile", "%v (%s)", runErr, g.relPath)
			}
			outPath := filepath.Join(buildDir, g.relPath)
			if writeErr := writeFileIfChanged(outPath, data, onWrite); writeErr != nil {
				fatalScript(p.FullName(), "GenerateFile", "%v", writeErr)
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

func (p *Package) validateHostCToolchain(op string) {
	if !p.hostPackage || p.dryRun {
		return
	}
	if p.tc == nil {
		fatalScript(p.FullName(), op, "host package %s requires a valid host C/C++ toolchain", p.FullName())
	}
	if errs := toolchain.ValidateToolchain(p.tc); len(errs) > 0 {
		fatalScript(p.FullName(), op, "host package %s requires a valid host C/C++ toolchain (%s): %v", p.FullName(), p.tc.Name, errs[0])
	}
}

func (p *Package) CC() string {
	p.validateHostCToolchain("CC")
	return p.tc.Tools.CC
}
func (p *Package) CXX() string {
	p.validateHostCToolchain("CXX")
	return p.tc.Tools.CXX
}
func (p *Package) AR() string {
	p.validateHostCToolchain("AR")
	return p.tc.Tools.AR
}
func (p *Package) Prefix() string { return p.tc.Prefix }
func (p *Package) CFlags() string {
	return strings.Join(DefaultBuildFlags(p.tc.Name, p.TargetOS()).CFlags, " ")
}
func (p *Package) CXXFlags() string {
	return strings.Join(DefaultBuildFlags(p.tc.Name, p.TargetOS()).CxxFlags, " ")
}
func (p *Package) LDFlags() string {
	return strings.Join(DefaultBuildFlags(p.tc.Name, p.TargetOS()).LdFlags, " ")
}
func (p *Package) ObjCopy() string {
	p.validateHostCToolchain("ObjCopy")
	return p.tc.Tools.OBJCOPY
}
func (p *Package) Size() string {
	p.validateHostCToolchain("Size")
	return p.tc.Tools.SIZE
}
func (p *Package) ObjDump() string {
	p.validateHostCToolchain("ObjDump")
	return p.tc.Tools.OBJDUMP
}
func (p *Package) NM() string {
	p.validateHostCToolchain("NM")
	return p.tc.Tools.NM
}

type InstalledPackage struct {
	Name       string
	Version    string
	InstallDir string
	IncludeDir string
	LibDir     string
	BinDir     string
	Libs       []string
	Deps       []string
}

func (ip *InstalledPackage) UpdateLibDir() {
	ip.LibDir = fs.DetectLibDir(ip.InstallDir)
}

func NewInstalledPackage(name, version, installDir string, libs []string) *InstalledPackage {
	return &InstalledPackage{
		Name:       name,
		Version:    version,
		InstallDir: installDir,
		IncludeDir: filepath.Join(installDir, "include"),
		LibDir:     fs.DetectLibDir(installDir),
		BinDir:     filepath.Join(installDir, "bin"),
		Libs:       libs,
	}
}

func (p *Package) AddKConfig(name string) *KConfigEntry {
	if len(p.kconfigEntries) > 0 {
		fatalScript(p.name, "AddKConfig", "only one kconfig entry per package is supported (existing: %q)", p.kconfigEntries[0].name)
	}
	k := &KConfigEntry{name: name}
	p.kconfigEntries = append(p.kconfigEntries, k)
	return k
}

func (p *Package) KConfigEntries() []*KConfigEntry { return p.kconfigEntries }

func (p *Package) SelectedPreset() string {
	if len(p.kconfigEntries) == 0 {
		return ""
	}
	k := p.kconfigEntries[0]
	if k.selectedPreset != "" {
		return k.selectedPreset
	}
	return k.defaultPreset
}

func (p *Package) kconfigConfigName() string {
	if len(p.kconfigEntries) > 0 && p.kconfigEntries[0].ConfigPath() != "" {
		return p.kconfigEntries[0].ConfigPath()
	}
	return ".config"
}

func (p *Package) EnsureConfig(srcDir string) bool {
	var entry *KConfigEntry
	if len(p.kconfigEntries) > 0 {
		entry = p.kconfigEntries[0]
	}
	generated, err := BindEnsureKConfigPreset(entry, srcDir, true, func(dir string, extraEnv map[string]string, args ...string) error {
		return p.runMakeInEnv(dir, extraEnv, args...)
	})
	if err != nil {
		fatalScript(p.name, "EnsureConfig", "%v", err)
	}
	return generated
}

func ApplyKConfigPatches(configPath string, patches map[string]string) error {
	if len(patches) == 0 {
		return nil
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", configPath, err)
	}
	lines := strings.Split(string(data), "\n")
	keys := make([]string, 0, len(patches))
	for k := range patches {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for i, line := range lines {
		for _, old := range keys {
			if patchLineMatches(line, old) {
				lines[i] = patches[old]
				break
			}
		}
	}
	if err := os.WriteFile(configPath, []byte(strings.Join(lines, "\n")), 0644); err != nil {
		return fmt.Errorf("write %s: %w", configPath, err)
	}
	return nil
}

func patchLineMatches(line, key string) bool {
	if strings.Contains(key, "=") {
		return strings.HasPrefix(line, key)
	}
	return strings.HasPrefix(line, key+"=")
}
