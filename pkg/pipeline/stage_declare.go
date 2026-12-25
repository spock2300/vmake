package pipeline

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/spock2300/vmake/internal/scriptcall"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/resolver"
)

func (s *declareStage) executeOnBuild() error {
	vlog.Info("")
	vlog.Info("Executing OnBuild...")

	s.allTargets = make(map[string]map[string]*api.Target)
	s.buildCtxs = make(map[string]*api.BuildContext)

	s.pkgMetaMap = make(map[string]build.PkgBuildMeta)
	for _, name := range s.rc.ctx.packageOrder() {
		node := s.rc.ctx.DepGraph.Packages[name]
		if !s.conf.needed[name] || node.Source == nil {
			continue
		}
		s.pkgMetaMap[name] = pkgBuildMetaFor(s.rc.ctx, node, s.rc.ctx.Resolver.VisibilityPath(name), false)
	}

	if err := s.executeMainPackages(s.conf.needed); err != nil {
		return err
	}

	return nil
}

func (s *declareStage) executeMainPackages(filter map[string]bool) error {
	for _, name := range s.rc.ctx.packageOrder() {
		if s.rc.ctx.Context != nil && s.rc.ctx.Context.Err() != nil {
			return s.rc.ctx.Context.Err()
		}
		node := s.rc.ctx.DepGraph.Packages[name]
		if !filter[name] || node.Pkg == nil {
			continue
		}
		if s.declarations[name] == 2 {
			continue
		}
		if s.declarations[name] != 0 {
			return fmt.Errorf("recursive or failed OnBuild declaration: %s -> %s", strings.Join(s.declarationPath, " -> "), name)
		}
		if err := s.executeOnePackage(name, node); err != nil {
			return err
		}
		if isHostPackage(s.rc.ctx, name) {
			if err := s.finalizeHostPackageBinding(name); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *declareStage) executeOnePackage(name string, node *resolver.PackageNode) (err error) {
	s.declarations[name] = 1
	s.declarationPath = append(s.declarationPath, name)
	defer func() {
		s.declarationPath = s.declarationPath[:len(s.declarationPath)-1]
		if err != nil {
			s.declarations[name] = 3
		}
	}()
	defer scriptcall.Recover(&err)
	bound, err := s.bindPackage(name)
	if err != nil {
		return err
	}
	if _, err := s.activateAndDeclarePackage(name, node, bound); err != nil {
		return err
	}
	s.declarations[name] = 2
	return nil
}

func (s *declareStage) activateAndDeclarePackage(name string, node *resolver.PackageNode, bound *packageBinding) (*api.BuildContext, error) {
	lookupBase := s.rc.cfg.GlobalValues
	flags, _ := packageGlobalFlagsFor(s.rc, node)
	buildCtx, err := ActivatePackage(s.rc.ctx, name, *s.source.pkgDirs[name], bound.toolchain, bound.values, ActivationOptions{
		SrcCodeDir:  s.source.srcCodeDirs[name],
		GlobalFlags: flags,
		Budget:      s.rc.budget,
		Callbacks: api.BindBuildCallbacks{
			Lookup: newConfigLookup(s.rc.ctx, name, lookupBase, func(pkg string) (map[string]any, bool) {
				binding := s.bindings[pkg]
				if binding == nil {
					return nil, false
				}
				return binding.values, true
			}),
			DepOutput: func(buildCtx *api.BuildContext, depRef string) string {
				return s.computeDepOutputFor(name, buildCtx, depRef)
			},
			DepBuildDir: func(buildCtx *api.BuildContext, depRef string) string {
				return s.computeDepBuildDirFor(name, buildCtx, depRef)
			},
			TargetOutput: func(buildCtx *api.BuildContext, caller *api.Target, ref, outName string) (string, error) {
				return s.resolveTargetOutput(name, buildCtx, caller, ref, outName)
			},
			TargetMeta: func(buildCtx *api.BuildContext, ref, key string) (any, bool, error) {
				return s.resolveTargetMeta(name, buildCtx, ref, key)
			},
			DepSrcDir:     func(depRef string) string { return s.computeDepSrcDir(name, depRef) },
			DepPackageDir: func(depRef string) string { return s.computeDepPackageDir(name, depRef) },
		},
	})
	if err != nil {
		return nil, err
	}
	if err := applyBuildContextConfig(buildCtx, node, s.rc.ctx, name, s.buildCtxs); err != nil {
		return nil, err
	}
	s.allTargets[name] = snapshotTargets(buildCtx)
	s.buildCtxs[name] = buildCtx
	return buildCtx, nil
}

func snapshotTargets(buildCtx *api.BuildContext) map[string]*api.Target {
	targets := make(map[string]*api.Target)
	for name, t := range buildCtx.GetTargets() {
		targets[name] = api.SnapshotTarget(t)
	}
	return targets
}

func (s *declareStage) computeDepSrcDir(currentPkg, depRef string) string {
	pkgName := canonicalPkgRef(s.rc.ctx, currentPkg, build.ParseDependencyRef(depRef).Package)
	if pkgName == "" || s.source.pkgDirs[pkgName] == nil {
		return ""
	}
	if currentPkg != "" {
		if err := checkPackageVisibility(s.rc.ctx, currentPkg, pkgName); err != nil {
			panic(&api.BuildScriptError{Package: currentPkg, Op: "DepSrcDir", Err: err})
		}
	}
	node := s.rc.ctx.DepGraph.Packages[pkgName]
	if node == nil || node.Pkg == nil {
		return ""
	}
	return s.source.effectiveSrcDir(pkgName)
}

func (s *declareStage) computeDepPackageDir(currentPkg, depRef string) string {
	validateDirectDepPackageRef(s.rc.ctx, currentPkg, depRef)
	pkgName := canonicalPkgRef(s.rc.ctx, currentPkg, build.ParseDependencyRef(depRef).Package)
	if pkgName == "" || s.source.pkgDirs[pkgName] == nil {
		return ""
	}
	return s.source.pkgDirs[pkgName].SourceDir
}

func validateDirectDepPackageRef(ctx *RuntimeContext, currentPkg, depRef string) {
	if ctx == nil || ctx.DepGraph == nil {
		return
	}
	pkgName := canonicalPkgRef(ctx, currentPkg, build.ParseDependencyRef(depRef).Package)
	if pkgName == "" || pkgName == currentPkg {
		return
	}
	if err := checkPackageVisibility(ctx, currentPkg, pkgName); err != nil {
		panic(&api.BuildScriptError{Package: currentPkg, Op: "DepPackageDir", Err: err})
	}
	directSrc, srcErr := hasDirectSourceDep(ctx, currentPkg, pkgName)
	if srcErr != nil {
		panic(&api.BuildScriptError{Package: currentPkg, Op: "DepPackageDir", Err: srcErr})
	}
	if !hasDirectNodeDep(ctx, currentPkg, pkgName) && !directSrc {
		panic(&api.BuildScriptError{
			Package: currentPkg,
			Op:      "DepPackageDir",
			Err:     fmt.Errorf("package %q is not a direct dependency of %q (add AddRequires(%q) or AddSourceRequires(%q))", pkgName, currentPkg, pkgName, pkgName),
		})
	}
}

func hasDirectSourceDep(ctx *RuntimeContext, fromPkg, toPkg string) (bool, error) {
	if ctx == nil || ctx.DepGraph == nil {
		return false, nil
	}
	srcDeps, err := activePackageSourceDeps(ctx, fromPkg)
	if err != nil {
		return false, err
	}
	return slices.Contains(srcDeps, toPkg), nil
}

func hasDirectNodeDep(ctx *RuntimeContext, fromPkg, toPkg string) bool {
	if ctx == nil || ctx.DepGraph == nil {
		return false
	}
	if ctx.DepGraph.Packages[fromPkg] == nil {
		return false
	}
	for _, dep := range ctx.packageDeps(fromPkg) {
		if canonicalPkgRef(ctx, fromPkg, dep) == toPkg {
			return true
		}
	}
	return false
}

func (s *declareStage) computeDepOutput(currentPkg, depRef string) string {
	return s.computeDepOutputFor(currentPkg, nil, depRef)
}

func (s *declareStage) logResults() {
	vlog.Verbose("")
	vlog.Verbose("Targets found:")
	for _, line := range targetListLines(s.allTargets) {
		vlog.Verbose("%s", line)
	}

	vlog.Info("")
	vlog.Info("Using toolchain: %s, optimization: %s, debug_info: %v, assertions: %v", s.rc.cfg.TcName, s.rc.cfg.Axes.Optimization, s.rc.cfg.Axes.DebugInfo, s.rc.cfg.Axes.Assertions)
}

func targetListLines(allTargets map[string]map[string]*api.Target) []string {
	lines := make([]string, 0)
	for _, pkgName := range slices.Sorted(maps.Keys(allTargets)) {
		targets := allTargets[pkgName]
		for _, targetName := range slices.Sorted(maps.Keys(targets)) {
			t := targets[targetName]
			defaultMark := ""
			testMark := ""
			if !t.IsDefault() {
				defaultMark = " [on-demand]"
			}
			if t.IsTest() {
				testMark = " [test]"
			}
			lines = append(lines, fmt.Sprintf("  - %s:%s (%s)%s%s", pkgName, t.Name(), t.Kind(), defaultMark, testMark))
		}
	}
	return lines
}
