package pipeline

import (
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/resolver"
)

type packageCallbackInput struct {
	Ctx          *RuntimeContext
	CallerUnit   string
	CurrentPkg   string
	GlobalValues map[string]any
	BoundValues  func(string) (map[string]any, bool)
	Mode         targetRefMode
	KnownTargets map[string]map[string]*api.Target
	PkgDirs      func(string) *api.PkgDirs
	TargetOS     func(string) string
	Cross        *targetCrossEnv
	DepSrcDir    func(string, *resolver.PackageNode) string
}

func buildPackageCallbacks(in packageCallbackInput) api.BindBuildCallbacks {
	callerUnit := in.CallerUnit
	if callerUnit == "" {
		callerUnit = in.Ctx.effectiveUnitName()
	}
	return api.BindBuildCallbacks{
		Lookup: newConfigLookup(in.Ctx, in.CurrentPkg, in.GlobalValues, in.BoundValues),
		DepSourceDir: func(depRef string) string {
			return resolveDepSourceDir(in.Ctx, in.CurrentPkg, depRef, in.DepSrcDir)
		},
		LookupDepSourceDir: func(depRef string) (string, bool) {
			return lookupDepSourceDir(in.Ctx, in.CurrentPkg, depRef, in.DepSrcDir)
		},
		TargetOutput: func(buildCtx *api.BuildContext, caller *api.Target, ref, outName string) (string, error) {
			res, err := resolveTargetReference(targetRefInput{
				Mode:         in.Mode,
				Op:           targetRefOpOutput,
				Ctx:          in.Ctx,
				CallerUnit:   callerUnit,
				CallerPkg:    in.CurrentPkg,
				CallerCtx:    buildCtx,
				CallerTarget: caller,
				RawRef:       ref,
				OutputName:   outName,
				KnownTargets: in.KnownTargets,
				PkgDirs:      in.PkgDirs,
				TargetOS:     in.TargetOS,
				Cross:        in.Cross,
			})
			if err != nil {
				return "", err
			}
			if in.Mode == targetRefDeclaration {
				return res.Token, nil
			}
			return res.OutputPath, nil
		},
		TargetMeta: func(buildCtx *api.BuildContext, ref, key string) (any, bool, error) {
			res, err := resolveTargetReference(targetRefInput{
				Mode:         in.Mode,
				Op:           targetRefOpMeta,
				Ctx:          in.Ctx,
				CallerUnit:   callerUnit,
				CallerPkg:    in.CurrentPkg,
				CallerCtx:    buildCtx,
				RawRef:       ref,
				MetaKey:      key,
				KnownTargets: in.KnownTargets,
				PkgDirs:      in.PkgDirs,
				TargetOS:     in.TargetOS,
				Cross:        in.Cross,
			})
			if err != nil {
				return nil, false, err
			}
			return res.MetaValue, res.MetaFound, nil
		},
	}
}

func resolveDepSourceDir(ctx *RuntimeContext, currentPkg, depRef string, resolve func(string, *resolver.PackageNode) string) string {
	validateDirectDepRef(ctx, "DepSourceDir", currentPkg, depRef)
	if ctx == nil || ctx.DepGraph == nil || resolve == nil {
		return ""
	}
	pkgName := canonicalPkgRef(ctx, currentPkg, build.ParseDependencyRef(depRef).Package)
	if pkgName == "" {
		return ""
	}
	depNode := ctx.DepGraph.Packages[pkgName]
	if depNode == nil || (depNode.Source == nil && depNode.Pkg == nil) {
		return ""
	}
	return resolve(pkgName, depNode)
}

func lookupDepSourceDir(ctx *RuntimeContext, currentPkg, depRef string, resolve func(string, *resolver.PackageNode) string) (string, bool) {
	if ctx == nil || ctx.DepGraph == nil {
		return "", false
	}
	pkgName := canonicalPkgRef(ctx, currentPkg, build.ParseDependencyRef(depRef).Package)
	if pkgName == "" {
		return "", false
	}
	if pkgName != currentPkg {
		if checkPackageVisibility(ctx, currentPkg, pkgName) != nil {
			return "", false
		}
		directSrc, srcErr := hasDirectSourceDep(ctx, currentPkg, pkgName)
		if srcErr != nil || (!hasDirectNodeDep(ctx, currentPkg, pkgName) && !directSrc) {
			return "", false
		}
	}
	if resolve == nil {
		return "", true
	}
	depNode := ctx.DepGraph.Packages[pkgName]
	if depNode == nil || (depNode.Source == nil && depNode.Pkg == nil) {
		return "", false
	}
	return resolve(pkgName, depNode), true
}

func (s *declareStage) targetResolverInput(mode targetRefMode, op targetRefOp, currentPkg string, currentCtx *api.BuildContext, callerTarget *api.Target, rawRef string) targetRefInput {
	return targetRefInput{
		Mode:         mode,
		Op:           op,
		Ctx:          s.rc.ctx,
		CallerUnit:   s.unitName,
		CallerPkg:    currentPkg,
		CallerCtx:    currentCtx,
		CallerTarget: callerTarget,
		RawRef:       rawRef,
		KnownTargets: s.allTargets,
		PkgDirs:      func(pkg string) *api.PkgDirs { return s.source.pkgDirs[pkg] },
		TargetOS: func(pkg string) string {
			return targetOSForPackage(s.rc.cfg.Platform, s.buildCtxs[pkg], s.source.layouts[pkg])
		},
		Cross: s.cross,
	}
}

func (s *declareStage) resolveTargetOutput(currentPkg string, currentCtx *api.BuildContext, callerTarget *api.Target, rawRef, outputName string) (string, error) {
	in := s.targetResolverInput(targetRefStrict, targetRefOpOutput, currentPkg, currentCtx, callerTarget, rawRef)
	in.OutputName = outputName
	res, err := resolveTargetReference(in)
	if err != nil {
		return "", err
	}
	return res.OutputPath, nil
}
