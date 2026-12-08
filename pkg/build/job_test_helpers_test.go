package build

import (
	"context"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type testSchedulerSpec struct {
	Graph       *BuildGraph
	Packages    map[string]PackageSpec
	Toolchain   *toolchain.Toolchain
	Platform    api.Platform
	Axes        api.BuildAxes
	Tools       *ResolvedTools
	GlobalFlags *[4][]string
	RootDir     string
	NumWorkers  int
	Session     *Session
}

func makeTestScheduler(spec testSchedulerSpec) *Scheduler {
	var flags [4][]string
	if spec.GlobalFlags != nil {
		flags = *spec.GlobalFlags
	}
	prof := newToolProfile(context.Background(), spec.Toolchain, spec.Platform, spec.Axes, flags, spec.Tools)
	s := &Scheduler{
		ctx:            context.Background(),
		graph:          spec.Graph,
		defaultProfile: prof,
		packages:       normalizePackageSpecs(spec.Graph, spec.Packages, prof.platform),
		ccWriter:       NewCompileCommandsWriter(),
		pkgGenerated:   make(map[string]bool),
		rootDir:        spec.RootDir,
		numWorkers:     spec.NumWorkers,
		hashes:         newFileHashCache(),
		stats:          NewBuildStats(),
		session:        spec.Session,
		canonCache:     newPathCanonCache(),
	}
	s.auditorFor()
	return s
}

func testBuildEnv(dirs map[string]*api.PkgDirs, packages map[string]*api.Package, toolchains map[string]*toolchain.Toolchain, session *Session, rootDir string) *BuildEnv {
	specs := make(map[string]PackageSpec, len(dirs))
	for name, d := range dirs {
		if d == nil {
			continue
		}
		specs[name] = PackageSpec{
			Pkg: packages[name],
			Layout: &PackageLayout{
				Dirs:     *d,
				BuildKey: "test-key-" + name,
				Ready:    true,
			},
			Toolchain: toolchains[name],
		}
	}
	return &BuildEnv{
		Packages: specs,
		Session:  session,
		RootDir:  rootDir,
	}
}

func testBuildJob(graph *BuildGraph, tc *toolchain.Toolchain, env *BuildEnv, axes api.BuildAxes, platform api.Platform, includeTests bool) *BuildJob {
	return &BuildJob{
		Env:          env,
		Graph:        graph,
		Toolchain:    tc,
		Platform:     platform,
		Axes:         axes,
		IncludeTests: includeTests,
	}
}

func testBuildPackages(dirs map[string]*api.PkgDirs) map[string]*api.Package {
	packages := make(map[string]*api.Package, len(dirs))
	for name, d := range dirs {
		if d != nil {
			packages[name] = api.NewPackage()
		}
	}
	return packages
}

func testPackageSpecsFromDirs(dirs map[string]string) map[string]PackageSpec {
	specs := make(map[string]PackageSpec, len(dirs))
	for name, dir := range dirs {
		specs[name] = PackageSpec{WorkspaceDir: dir}
	}
	return specs
}

func testPackageSpecsFromLayouts(layouts map[string]*PackageLayout) map[string]PackageSpec {
	specs := make(map[string]PackageSpec, len(layouts))
	for name, layout := range layouts {
		specs[name] = PackageSpec{Layout: layout}
	}
	return specs
}
