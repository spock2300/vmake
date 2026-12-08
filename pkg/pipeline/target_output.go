package pipeline

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
)

func formatTargetOutputToken(canonicalPkg, targetName, outputName string) string {
	if outputName != "" {
		return api.BindTargetOutputTokenPrefix() + canonicalPkg + ":" + targetName + "#" + outputName + ")"
	}
	return api.BindTargetOutputTokenPrefix() + canonicalPkg + ":" + targetName + ")"
}

func parseTargetOutputRef(ctx *RuntimeContext, currentPkg, rawRef string) (pkgName string, targetName string, samePkg bool, err error) {
	parsed, err := api.ParseDepRef(rawRef)
	if err != nil {
		return "", "", false, err
	}
	if parsed.Wildcard {
		return "", "", false, fmt.Errorf("wildcard target reference %q is not supported", rawRef)
	}
	if parsed.Qualified {
		if parsed.Pkg == "" {
			return currentPkg, parsed.Target, true, nil
		}
		resolvedPkg := canonicalPkgRef(ctx, currentPkg, parsed.Pkg)
		return resolvedPkg, parsed.Target, resolvedPkg == currentPkg, nil
	}
	if api.IsLocalPackageID(parsed.Pkg) || strings.Contains(parsed.Pkg, "/") {
		return "", "", false, fmt.Errorf("target reference %q must include ':target'", rawRef)
	}
	return currentPkg, parsed.Pkg, true, nil
}

func (s *declareStage) resolveDepTargetFor(currentPkg string, currentCtx *api.BuildContext, depRef, op string) (pkgName string, target *api.Target, pd *api.PkgDirs) {
	ref := build.ParseDependencyRef(depRef)
	var targetName string
	var samePkg bool
	if ref.HasTarget {
		if ref.Package == "" {
			pkgName = currentPkg
			targetName = ref.Target
			samePkg = true
		} else {
			pkgName = canonicalPkgRef(s.rc.ctx, currentPkg, ref.Package)
			targetName = ref.Target
			samePkg = pkgName == currentPkg
		}
	} else if ref.IsPackagePath() {
		pkgName = canonicalPkgRef(s.rc.ctx, currentPkg, ref.Package)
		samePkg = pkgName == currentPkg
	} else {
		pkgName = currentPkg
		targetName = ref.Package
		samePkg = true
	}
	if pkgName == "" {
		return "", nil, nil
	}
	pd = s.source.pkgDirs[pkgName]
	if pd == nil {
		return "", nil, nil
	}
	if currentPkg != "" && !samePkg {
		if err := checkPackageVisibility(s.rc.ctx, currentPkg, pkgName); err != nil {
			panic(&api.BuildScriptError{Package: currentPkg, Op: op, Err: err})
		}
	}
	var pkgTargets map[string]*api.Target
	if samePkg && currentCtx != nil {
		pkgTargets = currentCtx.GetTargets()
	} else {
		pkgTargets = s.resolveDepTargets()[pkgName]
	}
	if targetName == "" && len(pkgTargets) == 1 {
		for name := range pkgTargets {
			targetName = name
		}
	}
	if targetName == "" {
		return "", nil, nil
	}
	return pkgName, pkgTargets[targetName], pd
}

func (s *declareStage) computeDepBuildDirFor(currentPkg string, currentCtx *api.BuildContext, depRef string) string {
	_, target, pd := s.resolveDepTargetFor(currentPkg, currentCtx, depRef, "DepBuildDir")
	if target == nil || pd == nil {
		return ""
	}
	return pd.BuildDir
}

func (s *declareStage) computeDepOutputFor(currentPkg string, currentCtx *api.BuildContext, depRef string) string {
	pkgName, target, pd := s.resolveDepTargetFor(currentPkg, currentCtx, depRef, "DepOutput")
	if target == nil || pd == nil {
		return ""
	}
	platform := s.rc.cfg.Platform
	if bctx := s.buildCtxs[pkgName]; bctx != nil && bctx.TargetOS() != "" {
		platform.OS = bctx.TargetOS()
	} else if layout := s.source.layouts[pkgName]; layout != nil && layout.Platform.OS != "" {
		platform.OS = layout.Platform.OS
	}
	if target.Kind() == api.TargetVoid {
		out, err := build.ResolveTargetOutputPath(target, "", pd.SourceDir, pd.BuildDir, platform.OSOrHost())
		if err != nil {
			return ""
		}
		return out
	}
	if pd.BuildDir != "" {
		filename := api.TargetFilename(target.Kind(), target.Name(), platform.OSOrHost())
		return filepath.Join(pd.BuildDir, filename)
	}
	return ""
}

func (s *declareStage) resolveTargetOutput(currentPkg string, currentCtx *api.BuildContext, rawRef, outputName string) (string, error) {
	if strings.HasPrefix(rawRef, "@") {
		if s.crossUnitResolver == nil {
			return "", fmt.Errorf("cross-unit reference %q is not valid in a single-unit configuration", rawRef)
		}
		var callerTarget *api.Target
		if currentCtx != nil {
			callerTarget = api.BindActiveUseTargetOutputTarget(currentCtx)
		}
		return s.crossUnitResolver(currentPkg, callerTarget, rawRef, outputName)
	}
	pkgName, targetName, samePkg, err := parseTargetOutputRef(s.rc.ctx, currentPkg, rawRef)
	if err != nil {
		return "", err
	}
	if !samePkg {
		if !hasDirectNodeDep(s.rc.ctx, currentPkg, pkgName) {
			return "", fmt.Errorf("package %q is not a direct dependency of %q (add AddRequires(%q))", pkgName, currentPkg, pkgName)
		}
		if err := checkPackageVisibility(s.rc.ctx, currentPkg, pkgName); err != nil {
			return "", err
		}
	}
	var target *api.Target
	if samePkg {
		if currentCtx != nil {
			target = currentCtx.GetTargets()[targetName]
		}
		if target == nil {
			return "", fmt.Errorf("target %q not declared yet in package %q (declare it before referencing)", targetName, currentPkg)
		}
	} else {
		pkgTargets := s.resolveDepTargets()[pkgName]
		if pkgTargets != nil {
			target = pkgTargets[targetName]
		}
		if target == nil {
			return "", fmt.Errorf("target %q not found in package %q", targetName, pkgName)
		}
	}
	pd := s.source.pkgDirs[pkgName]
	if pd == nil {
		return "", fmt.Errorf("build directories not available for package %q", pkgName)
	}
	platform := s.rc.cfg.Platform
	if bctx := s.buildCtxs[pkgName]; bctx != nil && bctx.TargetOS() != "" {
		platform.OS = bctx.TargetOS()
	} else if layout := s.source.layouts[pkgName]; layout != nil && layout.Platform.OS != "" {
		platform.OS = layout.Platform.OS
	}
	return build.ResolveTargetOutputPath(target, outputName, pd.SourceDir, pd.BuildDir, platform.OSOrHost())
}

func resolveDryRunTargetOutput(ctx *RuntimeContext, currentPkg string, currentCtx *api.BuildContext, knownTargets map[string]map[string]*api.Target, rawRef, outputName string) (string, error) {
	if strings.HasPrefix(rawRef, "@") {
		parsed, err := api.ParseCrossUnitOutputRef(rawRef)
		if err != nil {
			return "", err
		}
		return formatCrossUnitTargetOutputToken(parsed.Unit, parsed.Pkg, parsed.Target, outputName), nil
	}
	pkgName, targetName, samePkg, err := parseTargetOutputRef(ctx, currentPkg, rawRef)
	if err != nil {
		return "", err
	}
	if !samePkg {
		if !hasDirectNodeDep(ctx, currentPkg, pkgName) {
			return "", fmt.Errorf("package %q is not a direct dependency of %q (add AddRequires(%q))", pkgName, currentPkg, pkgName)
		}
		if err := checkPackageVisibility(ctx, currentPkg, pkgName); err != nil {
			return "", err
		}
	}
	if samePkg {
		var target *api.Target
		if currentCtx != nil {
			target = currentCtx.GetTargets()[targetName]
		}
		if target == nil {
			return "", fmt.Errorf("target %q not declared yet in package %q (declare it before referencing)", targetName, currentPkg)
		}
		if err := validateTargetOutputSelection(target, outputName); err != nil {
			return "", err
		}
		return formatTargetOutputToken(pkgName, targetName, outputName), nil
	}
	node := ctx.DepGraph.Packages[pkgName]
	if node == nil || node.Pkg == nil || !IsPackageSourcePresent(ctx, pkgName, node) {
		return formatTargetOutputToken(pkgName, targetName, outputName), nil
	}
	if knownTargets != nil {
		if pkgTargets, ok := knownTargets[pkgName]; ok {
			target := pkgTargets[targetName]
			if target == nil {
				return "", fmt.Errorf("target %q not found in package %q", targetName, pkgName)
			}
			if err := validateTargetOutputSelection(target, outputName); err != nil {
				return "", err
			}
		}
	}
	return formatTargetOutputToken(pkgName, targetName, outputName), nil
}

func validateTargetOutputSelection(target *api.Target, outputName string) error {
	if outputName != "" {
		named := target.NamedOutputs()
		if _, ok := named[outputName]; !ok {
			return api.BindNamedOutputNotFoundError(target.Name(), outputName)
		}
		return nil
	}
	if target.Kind() != api.TargetVoid {
		return nil
	}
	outs := target.Outputs()
	if len(outs) == 0 {
		return api.BindNamedOutputNotFoundError(target.Name(), "")
	}
	if len(outs) > 1 {
		return fmt.Errorf("TargetVoid %q declares %d outputs; pass an explicit output name", target.Name(), len(outs))
	}
	return nil
}

func (s *declareStage) resolveTargetMeta(currentPkg string, currentCtx *api.BuildContext, rawRef, key string) (any, bool, error) {
	if strings.HasPrefix(rawRef, "@") {
		if s.crossUnitMetaResolver == nil {
			return nil, false, fmt.Errorf("cross-unit reference %q is not valid in a single-unit configuration", rawRef)
		}
		return s.crossUnitMetaResolver(currentPkg, rawRef, key)
	}
	pkgName, targetName, samePkg, err := parseTargetOutputRef(s.rc.ctx, currentPkg, rawRef)
	if err != nil {
		return nil, false, err
	}
	if !samePkg {
		if !hasDirectNodeDep(s.rc.ctx, currentPkg, pkgName) {
			return nil, false, fmt.Errorf("package %q is not a direct dependency of %q (add AddRequires(%q))", pkgName, currentPkg, pkgName)
		}
		if err := checkPackageVisibility(s.rc.ctx, currentPkg, pkgName); err != nil {
			return nil, false, err
		}
	}
	var target *api.Target
	if samePkg {
		if currentCtx != nil {
			target = currentCtx.GetTargets()[targetName]
		}
		if target == nil {
			return nil, false, fmt.Errorf("target %q not declared yet in package %q (declare it before referencing)", targetName, currentPkg)
		}
	} else {
		pkgTargets := s.resolveDepTargets()[pkgName]
		if pkgTargets != nil {
			target = pkgTargets[targetName]
		}
		if target == nil {
			return nil, false, fmt.Errorf("target %q not found in package %q", targetName, pkgName)
		}
	}
	val, ok := target.Meta()[key]
	return val, ok, nil
}

func resolveDryRunTargetMeta(ctx *RuntimeContext, currentPkg string, currentCtx *api.BuildContext, knownTargets map[string]map[string]*api.Target, rawRef, key string) (any, bool, error) {
	pkgName, targetName, samePkg, err := parseTargetOutputRef(ctx, currentPkg, rawRef)
	if err != nil {
		return nil, false, err
	}
	if !samePkg {
		if !hasDirectNodeDep(ctx, currentPkg, pkgName) {
			return nil, false, fmt.Errorf("package %q is not a direct dependency of %q (add AddRequires(%q))", pkgName, currentPkg, pkgName)
		}
		if err := checkPackageVisibility(ctx, currentPkg, pkgName); err != nil {
			return nil, false, err
		}
	}
	if samePkg {
		var target *api.Target
		if currentCtx != nil {
			target = currentCtx.GetTargets()[targetName]
		}
		if target == nil {
			return nil, false, fmt.Errorf("target %q not declared yet in package %q (declare it before referencing)", targetName, currentPkg)
		}
		val, ok := target.Meta()[key]
		return val, ok, nil
	}
	if knownTargets != nil {
		if pkgTargets, ok := knownTargets[pkgName]; ok {
			target := pkgTargets[targetName]
			if target == nil {
				return nil, false, fmt.Errorf("target %q not found in package %q", targetName, pkgName)
			}
			val, ok := target.Meta()[key]
			return val, ok, nil
		}
	}
	return nil, false, nil
}
