package pipeline

import (
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
)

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
		KnownTargets: s.resolveDepTargets(),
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

func (s *declareStage) resolveTargetMeta(currentPkg string, currentCtx *api.BuildContext, rawRef, key string) (any, bool, error) {
	in := s.targetResolverInput(targetRefStrict, targetRefOpMeta, currentPkg, currentCtx, nil, rawRef)
	in.MetaKey = key
	res, err := resolveTargetReference(in)
	if err != nil {
		return nil, false, err
	}
	return res.MetaValue, res.MetaFound, nil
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
