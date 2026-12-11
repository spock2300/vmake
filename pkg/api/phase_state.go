package api

import (
	"context"

	"github.com/spock2300/vmake/internal/buildruntime"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type BindPhase uint8

const (
	BindPhaseConfigureDeps BindPhase = iota + 1
	BindPhaseBuild
	BindPhaseInstall
	BindPhaseClean
)

func (p BindPhase) String() string {
	switch p {
	case BindPhaseConfigureDeps:
		return "OnConfigureDeps"
	case BindPhaseBuild:
		return "OnBuild"
	case BindPhaseInstall:
		return "OnInstall"
	case BindPhaseClean:
		return "OnClean"
	}
	return "unknown phase"
}

type BindEnsureConfigFunc func(srcDir string, runMake func(dir string, extraEnv map[string]string, args ...string) error) (bool, error)

type BindPhaseFacts struct {
	Phase               BindPhase
	Name                string
	Package             *Package
	Dirs                PkgDirs
	SrcCodeDir          string
	Platform            Platform
	Toolchain           *toolchain.Toolchain
	GlobalFlags         [4][]string
	VisibilityHidden    bool
	HostPackage         bool
	CompilerIndependent bool
	EnsureConfig        BindEnsureConfigFunc
	Budget              *buildruntime.Budget
	Context             context.Context
}

type BindPhaseState struct {
	phase                   BindPhase
	pkgName                 string
	pkg                     *Package
	dirs                    PkgDirs
	srcCodeDir              string
	tc                      *toolchain.Toolchain
	platform                Platform
	globalCFlags            []string
	globalCxxFlags          []string
	globalLdFlags           []string
	globalLinks             []string
	defaultVisibilityHidden bool
	hostPackage             bool
	compilerIndependent     bool
	ensureConfigFn          BindEnsureConfigFunc
	buildRuntime            *buildruntime.Budget
	buildContext            context.Context
}

type BindPhaseError struct {
	Phase   BindPhase
	Package string
	Fact    string
	Err     error
}

func (e *BindPhaseError) Error() string {
	if e == nil {
		return "<nil>"
	}
	msg := e.Phase.String()
	if e.Package != "" {
		msg += ": package " + e.Package
	}
	if e.Fact != "" {
		msg += ": missing " + e.Fact
	}
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *BindPhaseError) Unwrap() error { return e.Err }

type bindPhaseNeeds struct {
	pkg       bool
	sourceDir bool
	buildDir  bool
	platform  bool
	toolchain bool
}

func (p BindPhase) needs() bindPhaseNeeds {
	switch p {
	case BindPhaseConfigureDeps:
		return bindPhaseNeeds{pkg: true}
	case BindPhaseBuild:
		return bindPhaseNeeds{pkg: true, sourceDir: true, platform: true}
	case BindPhaseInstall:
		return bindPhaseNeeds{pkg: true, sourceDir: true, buildDir: true, platform: true, toolchain: true}
	case BindPhaseClean:
		return bindPhaseNeeds{pkg: true, sourceDir: true, buildDir: true, platform: true}
	}
	return bindPhaseNeeds{}
}

func BindNewPhaseState(f BindPhaseFacts) (BindPhaseState, error) {
	needs := f.Phase.needs()
	fail := func(fact string) (BindPhaseState, error) {
		return BindPhaseState{}, &BindPhaseError{Phase: f.Phase, Package: f.Name, Fact: fact}
	}
	switch {
	case f.Phase == 0:
		return fail("Phase")
	case f.Name == "":
		return fail("Name")
	case needs.pkg && f.Package == nil:
		return fail("Package")
	case needs.sourceDir && f.Dirs.SourceDir == "":
		return fail("Dirs.SourceDir")
	case needs.buildDir && f.Dirs.BuildDir == "":
		return fail("Dirs.BuildDir")
	case needs.platform && f.Platform.OS == "":
		return fail("Platform.OS")
	case needs.toolchain && f.Toolchain == nil && !f.CompilerIndependent:
		return fail("Toolchain")
	}

	s := BindPhaseState{
		phase:                   f.Phase,
		pkgName:                 f.Name,
		pkg:                     f.Package,
		dirs:                    f.Dirs,
		srcCodeDir:              f.SrcCodeDir,
		tc:                      f.Toolchain,
		platform:                f.Platform,
		globalCFlags:            f.GlobalFlags[0],
		globalCxxFlags:          f.GlobalFlags[1],
		globalLdFlags:           f.GlobalFlags[2],
		globalLinks:             f.GlobalFlags[3],
		defaultVisibilityHidden: f.VisibilityHidden,
		hostPackage:             f.HostPackage,
		compilerIndependent:     f.CompilerIndependent,
		ensureConfigFn:          f.EnsureConfig,
		buildContext:            f.Context,
	}
	if f.Budget != nil && f.Budget.Jobs >= 1 {
		budget := *f.Budget
		s.buildRuntime = &budget
	}
	return s, nil
}

func bindPhaseFactsName(f BindPhaseFacts) BindPhaseFacts {
	if f.Name == "" && f.Package != nil {
		f.Name = f.Package.FullName()
	}
	return f
}
