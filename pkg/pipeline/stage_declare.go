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
	for _, name := range s.rc.ctx.Resolver.GetOrder() {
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
	for _, name := range s.rc.ctx.Resolver.GetOrder() {
		if s.rc.ctx.Context != nil && s.rc.ctx.Context.Err() != nil {
			return s.rc.ctx.Context.Err()
		}
		node := s.rc.ctx.DepGraph.Packages[name]
		if !filter[name] || node.Pkg == nil {
			continue
		}
		if s.declarations[name] == 2 {
			if s.scopeValues != nil {
				if _, err := s.bindPackage(name); err != nil {
					return err
				}
			}
			continue
		}
		if s.declarations[name] != 0 {
			return fmt.Errorf("recursive or failed OnBuild declaration: %s -> %s", strings.Join(s.declarationPath, " -> "), name)
		}
		if err := s.executeOnePackage(name, node); err != nil {
			return err
		}
		if isHostPackageNode(node) {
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
	lookupBase := s.scopeValues
	if lookupBase == nil {
		lookupBase = s.rc.cfg.GlobalValues
	}
	flags, _ := packageGlobalFlagsFor(s.rc, node)
	buildCtx, err := ActivatePackage(s.rc.ctx, name, *s.source.pkgDirs[name], bound.toolchain, bound.values, ActivationOptions{
		SrcCodeDir:  s.source.srcCodeDirs[name],
		GlobalFlags: flags,
		Budget:      s.rc.budget,
		Configure: func(buildCtx *api.BuildContext) {
			api.BindSetConfigLookup(&buildCtx.ConfigAccessor, newConfigLookup(s.rc.ctx, name, lookupBase, func(pkg string) (map[string]any, bool) {
				binding := s.bindings[pkg]
				if binding == nil {
					return nil, false
				}
				return binding.values, true
			}))
			api.BindSetDepOutputFunc(buildCtx, func(depRef string) string { return s.computeDepOutputFor(name, buildCtx, depRef) })
			api.BindSetDepBuildDirFunc(buildCtx, func(depRef string) string { return s.computeDepBuildDirFor(name, buildCtx, depRef) })
			api.BindTargetOutputResolver(buildCtx, func(ref, outName string) (string, error) {
				return s.resolveTargetOutput(name, buildCtx, ref, outName)
			})
			api.BindTargetMetaResolver(buildCtx, func(ref, key string) (any, bool, error) {
				return s.resolveTargetMeta(name, buildCtx, ref, key)
			})
			api.BindSetDepSrcDirFunc(buildCtx, func(depRef string) string { return s.computeDepSrcDir(name, depRef) })
			api.BindSetDepPackageDirFunc(buildCtx, func(depRef string) string { return s.computeDepPackageDir(name, depRef) })
		},
	})
	if err != nil {
		return nil, err
	}
	applyBuildContextConfig(buildCtx, node, s.rc.ctx, name, s.buildCtxs)
	targets := make(map[string]*api.Target)
	for targetName, target := range buildCtx.GetTargets() {
		targets[targetName] = api.SnapshotTarget(target)
	}
	s.allTargets[name] = targets
	s.buildCtxs[name] = buildCtx
	return buildCtx, nil
}

func (s *declareStage) resolveDepTargets() map[string]map[string]*api.Target {
	return s.allTargets
}

// computeDepSrcDir resolves a dependency reference to that package's upstream
// source root. Target names are accepted for symmetry with computeDepOutput but
// do not affect the result.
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
	pkgName := canonicalPkgRef(s.rc.ctx, currentPkg, build.ParseDependencyRef(depRef).Package)
	if pkgName == "" || s.source.pkgDirs[pkgName] == nil {
		validateDirectDepPackageRef(s.rc.ctx, currentPkg, depRef)
		return ""
	}
	if pkgName != currentPkg && !hasDirectNodeDep(s.rc.ctx, currentPkg, pkgName) {
		panic(&api.BuildScriptError{
			Package: currentPkg,
			Op:      "DepPackageDir",
			Err:     fmt.Errorf("package %q is not a direct dependency of %q (add AddRequires(%q))", pkgName, currentPkg, pkgName),
		})
	}
	return s.source.pkgDirs[pkgName].SourceDir
}

func validateDirectDepPackageRef(ctx *RuntimeContext, currentPkg, depRef string) {
	if ctx == nil || ctx.DepGraph == nil {
		return
	}
	pkgName := canonicalPkgRef(ctx, currentPkg, build.ParseDependencyRef(depRef).Package)
	if pkgName == "" {
		return
	}
	if pkgName != currentPkg && !hasDirectNodeDep(ctx, currentPkg, pkgName) {
		panic(&api.BuildScriptError{
			Package: currentPkg,
			Op:      "DepPackageDir",
			Err:     fmt.Errorf("package %q is not a direct dependency of %q (add AddRequires(%q))", pkgName, currentPkg, pkgName),
		})
	}
}

func hasDirectNodeDep(ctx *RuntimeContext, fromPkg, toPkg string) bool {
	if ctx == nil || ctx.DepGraph == nil {
		return false
	}
	node := ctx.DepGraph.Packages[fromPkg]
	if node == nil {
		return false
	}
	for _, dep := range node.Deps {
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
				defaultMark = " [disabled]"
			}
			if t.IsTest() {
				testMark = " [test]"
			}
			lines = append(lines, fmt.Sprintf("  - %s:%s (%s)%s%s", pkgName, t.Name(), t.Kind(), defaultMark, testMark))
		}
	}
	return lines
}
