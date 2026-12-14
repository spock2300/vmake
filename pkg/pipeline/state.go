package pipeline

import (
	"github.com/spock2300/vmake/internal/buildruntime"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
)

type runContext struct {
	ctx             *RuntimeContext
	opts            BuildOptions
	cfg             *buildConfig
	session         *build.Session
	budget          *buildruntime.Budget
	globalFlags     [4][]string
	globalFlagsHash string
}

type configStage struct {
	needed        NeededSet
	allPkgOptions map[string]map[string]any
}

type sourceStage struct {
	rc                *runContext
	conf              *configStage
	pkgDirs           map[string]*api.PkgDirs
	srcCodeDirs       map[string]string
	layouts           map[string]*build.PackageLayout
	patchHashes       map[string]string
	sourceSeeds       map[string]string
	sourceCommits     map[string]string
	sourceVersions    map[string]string
	containerCommits  map[string]string
	containerVersions map[string]string
	containerTrees    map[string]string
	offline           bool
	locked            bool
	dryRun            bool
	pruneLock         bool
	skipLayout        bool
	dryRunDepsDir     string
}

type declareStage struct {
	rc                    *runContext
	conf                  *configStage
	source                *sourceStage
	bindings              map[string]*packageBinding
	declarations          map[string]uint8
	declarationPath       []string
	allTargets            map[string]map[string]*api.Target
	pkgMetaMap            map[string]build.PkgBuildMeta
	buildCtxs             map[string]*api.BuildContext
	unitName              string
	crossUnitResolver     func(callerPkg string, callerTarget *api.Target, ref, outName string) (string, error)
	crossUnitMetaResolver func(callerPkg, ref, key string) (any, bool, error)
}

type planStage struct {
	graph *build.BuildGraph
	job   *build.BuildJob
}
