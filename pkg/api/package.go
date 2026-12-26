package api

import (
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"

	"github.com/spock2300/vmake/internal/scriptwatch"
)

type TargetKind string

const (
	TargetBinary TargetKind = "binary"
	TargetStatic TargetKind = "static"
	TargetShared TargetKind = "shared"
	TargetObject TargetKind = "object"
	TargetVoid   TargetKind = "void"
)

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
type CleanFunc func(ctx *CleanContext)

type PkgDirs struct {
	SourceDir  string
	BuildDir   string
	InstallDir string
}

const (
	buildDirPlaceholder     = "$builddir"
	targetOutputTokenPrefix = "$target_output("
)

// BindBuildDirToken returns the internal placeholder prefix used when BuildPath
// is evaluated before a package has a resolved BuildDir.
func BindBuildDirToken() string { return buildDirPlaceholder }

// BindTargetOutputTokenPrefix returns the internal prefix used for symbolic
// target-output references during declarative inspection.
func BindTargetOutputTokenPrefix() string { return targetOutputTokenPrefix }

type buildGenerator struct {
	relPath string
	run     func() ([]byte, error)
}

type scriptModuleBinding struct {
	containerID string
	dir         string
}

type Package struct {
	repo               string
	name               string
	gitURLs            []string
	homepage           string
	description        string
	license            string
	versions           map[string]string
	submodules         bool
	requires           Requires
	sourceRequires     Requires
	configFuncs        []ConfigFunc
	configureDepsFuncs []ConfigureDepsFunc
	buildFuncs         []BuildFunc
	cleanFuncs         []CleanFunc
	scriptDir          string
	patches            []string
	scriptDigest       string
	scriptModules      map[string]scriptModuleBinding
	scriptScope        func(string, func())
	scriptReadOnly     bool
}

func NewPackage() *Package {
	return &Package{
		versions: make(map[string]string),
	}
}

func (p *Package) fullName() string {
	if p == nil {
		return ""
	}
	if p.repo == "" {
		return p.name
	}
	return p.repo + "/" + p.name
}

func (p *Package) AddRequires(deps ...string) *Package {
	p.getRequires().declare(p.fullName(), "AddRequires", Condition{}, "", deps...)
	return p
}

func (p *Package) AddSourceRequires(deps ...string) *Package {
	p.getSourceRequires().declare(p.fullName(), "AddSourceRequires", Condition{}, "", deps...)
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

func (p *Package) OnClean(fn CleanFunc) *Package {
	p.cleanFuncs = append(p.cleanFuncs, fn)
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

func (p *Package) setVersions(versions map[string]string) *Package {
	p.versions = versions
	return p
}

func (p *Package) SetSubmodules(v bool) *Package {
	p.submodules = v
	return p
}

func (p *Package) setRepo(repo string) *Package {
	p.repo = repo
	return p
}

func (p *Package) setName(name string) *Package {
	p.name = name
	return p
}

func (p *Package) setScriptDir(dir string) *Package {
	p.scriptDir = dir
	return p
}

func (p *Package) AddPatches(paths ...string) *Package {
	p.patches = append(p.patches, paths...)
	return p
}

func (p *Package) setPatches(paths ...string) *Package {
	p.patches = paths
	return p
}

func (p *Package) getVersions() []string {
	versions := make([]string, 0, len(p.versions))
	for v := range p.versions {
		versions = append(versions, v)
	}
	return versions
}

func (p *Package) selectVersion(constraint string) (string, error) {
	versions := p.getVersions()
	if len(versions) == 0 {
		return "", fmt.Errorf("no versions available for %s", p.fullName())
	}
	version, ok := MatchVersion(versions, constraint)
	if !ok {
		return "", fmt.Errorf("no version matching %s for %s (available: %v)", constraint, p.fullName(), versions)
	}
	return version, nil
}

func (p *Package) selectVersionMulti(constraints []string) (string, error) {
	return BindSelectVersion(p.fullName(), p.getVersions(), constraints)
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

	selected, ok := matchConstraints(versions, parsedConstraints)
	if !ok {
		return "", fmt.Errorf("no version matching [%s] for %s (available: %v)",
			strings.Join(constraints, ", "), name, versions)
	}
	return selected, nil
}

func (p *Package) getRequires() *Requires {
	if p.requires.sealed {
		snapshot := p.requires
		return &snapshot
	}
	return &p.requires
}
func (p *Package) getSourceRequires() *Requires {
	if p.sourceRequires.sealed {
		snapshot := p.sourceRequires
		return &snapshot
	}
	return &p.sourceRequires
}
func (p *Package) getRef(version string) string { return p.versions[version] }
func (p *Package) Patches() []string            { return slices.Clone(p.patches) }
func (p *Package) RecipeDir() string            { return p.scriptDir }
func (p *Package) RecipePath(elem ...string) string {
	return joinRequiredBasePath(p.fullName(), "RecipePath", "recipe directory is not set", p.RecipeDir(), elem...)
}
func normalizeScriptPanic(pkgName string, r any) *BuildScriptError {
	if existing, ok := r.(*BuildScriptError); ok {
		if existing.Package == "" {
			existing.Package = pkgName
		}
		return existing
	}
	if err, ok := r.(error); ok {
		return &BuildScriptError{Package: pkgName, Op: "panic", Err: err}
	}
	return &BuildScriptError{Package: pkgName, Op: "panic", Err: fmt.Errorf("%v", r)}
}

func RunScriptSafe(pkgName string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			panic(normalizeScriptPanic(pkgName, r))
		}
	}()
	scriptwatch.Run(fn)
}

func execFuncs[T any](pkgName, dir string, scope func(string, func()), funcs []T, fn func(T)) {
	defer func() {
		if r := recover(); r != nil {
			panic(normalizeScriptPanic(pkgName, r))
		}
	}()
	execInDir(pkgName, dir, scope, func() {
		for _, f := range funcs {
			scriptwatch.Run(func() { fn(f) })
		}
	})
}

func (p *Package) ScriptModuleDir(modulePath string) string {
	mod, ok := p.lookupScriptModule(modulePath)
	if !ok || mod.dir == "" {
		fatalScript(p.fullName(), "ScriptModuleDir", "script module %q is not mounted in this package", modulePath)
	}
	return mod.dir
}

func (p *Package) ScriptModulePackage(modulePath, relPkg string) string {
	mod, ok := p.lookupScriptModule(modulePath)
	if !ok {
		fatalScript(p.fullName(), "ScriptModulePackage", "script module %q is not mounted in this package", modulePath)
	}
	rel, err := normalizeScriptModuleRelPkg(relPkg)
	if err != nil {
		fatalScript(p.fullName(), "ScriptModulePackage", "%v", err)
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

func BindPatchedKConfig(text string, patches map[string]string) string {
	if len(patches) == 0 {
		return text
	}
	lines := strings.Split(text, "\n")
	keys := slices.Sorted(maps.Keys(patches))
	for i, line := range lines {
		for _, old := range keys {
			if patchLineMatches(line, old) {
				lines[i] = patches[old]
				break
			}
		}
	}
	return strings.Join(lines, "\n")
}

func patchLineMatches(line, key string) bool {
	if strings.Contains(key, "=") {
		return strings.HasPrefix(line, key)
	}
	return strings.HasPrefix(line, key+"=")
}
