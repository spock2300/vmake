package pipeline

import (
	"path/filepath"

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
	DepOutput    func(*api.BuildContext, string) string
	DepBuildDir  func(*api.BuildContext, string) string
	DepSrcDir    func(string, *resolver.PackageNode) string
	DepRecipeDir func(string, *resolver.PackageNode) string
}

func buildPackageCallbacks(in packageCallbackInput) api.BindBuildCallbacks {
	depOutput := in.DepOutput
	if depOutput == nil {
		depOutput = func(*api.BuildContext, string) string { return "" }
	}
	depBuildDir := in.DepBuildDir
	if depBuildDir == nil {
		depBuildDir = func(*api.BuildContext, string) string { return "" }
	}
	callerUnit := in.CallerUnit
	if callerUnit == "" {
		callerUnit = in.Ctx.effectiveUnitName()
	}
	return api.BindBuildCallbacks{
		Lookup:      newConfigLookup(in.Ctx, in.CurrentPkg, in.GlobalValues, in.BoundValues),
		DepOutput:   depOutput,
		DepBuildDir: depBuildDir,
		DepSrcDir: func(depRef string) string {
			return resolveDepSrcDir(in.Ctx, in.CurrentPkg, depRef, in.DepSrcDir)
		},
		DepPackageDir: func(depRef string) string {
			return resolveDepPackageDir(in.Ctx, in.CurrentPkg, depRef, in.DepRecipeDir)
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

func resolveDepSrcDir(ctx *RuntimeContext, currentPkg, depRef string, resolve func(string, *resolver.PackageNode) string) string {
	if ctx == nil || ctx.DepGraph == nil || resolve == nil {
		return ""
	}
	pkgName := canonicalPkgRef(ctx, currentPkg, build.ParseDependencyRef(depRef).Package)
	if pkgName == "" {
		return ""
	}
	depNode := ctx.DepGraph.Packages[pkgName]
	if depNode == nil || depNode.Pkg == nil {
		return ""
	}
	if currentPkg != "" {
		if err := checkPackageVisibility(ctx, currentPkg, pkgName); err != nil {
			panic(&api.BuildScriptError{Package: currentPkg, Op: "DepSrcDir", Err: err})
		}
	}
	return resolve(pkgName, depNode)
}

func resolveDepPackageDir(ctx *RuntimeContext, currentPkg, depRef string, resolve func(string, *resolver.PackageNode) string) string {
	validateDirectDepPackageRef(ctx, currentPkg, depRef)
	if ctx == nil || ctx.DepGraph == nil || resolve == nil {
		return ""
	}
	pkgName := canonicalPkgRef(ctx, currentPkg, build.ParseDependencyRef(depRef).Package)
	if pkgName == "" {
		return ""
	}
	depNode := ctx.DepGraph.Packages[pkgName]
	if depNode == nil || depNode.Source == nil {
		return ""
	}
	return resolve(pkgName, depNode)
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

func (s *declareStage) computeDepBuildDirFor(currentPkg string, currentCtx *api.BuildContext, depRef string) string {
	res, err := resolveTargetReference(s.targetResolverInput(targetRefStrict, targetRefOpTarget, currentPkg, currentCtx, nil, depRef))
	if err != nil {
		panic(&api.BuildScriptError{Package: currentPkg, Op: "DepBuildDir", Err: err})
	}
	if !res.Found || res.Target == nil {
		return ""
	}
	if pd := s.source.pkgDirs[res.Package]; pd != nil {
		return pd.BuildDir
	}
	return ""
}

func (s *declareStage) computeDepOutputFor(currentPkg string, currentCtx *api.BuildContext, depRef string) string {
	res, err := resolveTargetReference(s.targetResolverInput(targetRefStrict, targetRefOpTarget, currentPkg, currentCtx, nil, depRef))
	if err != nil {
		panic(&api.BuildScriptError{Package: currentPkg, Op: "DepOutput", Err: err})
	}
	if !res.Found || res.Target == nil {
		return ""
	}
	pd := s.source.pkgDirs[res.Package]
	if pd == nil {
		return ""
	}
	targetOS := targetOSForPackage(s.rc.cfg.Platform, s.buildCtxs[res.Package], s.source.layouts[res.Package])
	if res.Target.Kind() == api.TargetVoid {
		out, err := build.ResolveTargetOutputPath(res.Target, "", pd.SourceDir, pd.BuildDir, targetOS)
		if err != nil {
			return ""
		}
		return out
	}
	if pd.BuildDir != "" {
		filename := api.TargetFilename(res.Target.Kind(), res.Target.Name(), targetOS)
		return filepath.Join(pd.BuildDir, filename)
	}
	return ""
}
