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
		return api.TargetOutputTokenPrefix + canonicalPkg + ":" + targetName + "#" + outputName + ")"
	}
	return api.TargetOutputTokenPrefix + canonicalPkg + ":" + targetName + ")"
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

func resolveTargetOutputPath(target *api.Target, outputName, sourceDir, buildDir, targetOS string) (string, error) {
	if target == nil {
		return "", fmt.Errorf("target is nil")
	}
	primaryPath := ""
	if target.Kind() != api.TargetVoid {
		if buildDir == "" {
			return "", fmt.Errorf("build directory is not available for target %q", target.Name())
		}
		primaryPath = filepath.Join(buildDir, api.TargetFilename(target.Kind(), target.Name(), targetOS))
	}
	if outputName != "" {
		named := target.NamedOutputs()
		rawPath, ok := named[outputName]
		if !ok {
			return "", fmt.Errorf("target %q has no named output %q", target.Name(), outputName)
		}
		return expandTargetOutputTemplate(rawPath, sourceDir, buildDir, primaryPath), nil
	}
	if target.Kind() != api.TargetVoid {
		return primaryPath, nil
	}
	outs := target.Outputs()
	if len(outs) == 0 {
		return "", fmt.Errorf("TargetVoid %q declares no outputs; call AddOutputs/AddNamedOutput or pass a named output", target.Name())
	}
	if len(outs) > 1 {
		return "", fmt.Errorf("TargetVoid %q declares %d outputs; pass an explicit output name", target.Name(), len(outs))
	}
	return expandTargetOutputTemplate(outs[0], sourceDir, buildDir, primaryPath), nil
}

func expandTargetOutputTemplate(rawPath, sourceDir, buildDir, primaryPath string) string {
	expanded := rawPath
	if primaryPath != "" {
		expanded = strings.ReplaceAll(expanded, "{output}", primaryPath)
	}
	if buildDir != "" {
		slashed := filepath.ToSlash(expanded)
		if slashed == api.BuildDirToken {
			expanded = buildDir
		} else if prefix := api.BuildDirToken + "/"; strings.HasPrefix(slashed, prefix) {
			expanded = filepath.Join(buildDir, filepath.FromSlash(strings.TrimPrefix(slashed, prefix)))
		}
	}
	if !filepath.IsAbs(expanded) && sourceDir != "" {
		expanded = filepath.Join(sourceDir, expanded)
	}
	return filepath.Clean(expanded)
}

func (s *declareStage) computeDepBuildDirFor(currentPkg string, currentCtx *api.BuildContext, depRef string) string {
	ref := build.ParseDependencyRef(depRef)
	var pkgName, targetName string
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
		return ""
	}
	pd := s.source.pkgDirs[pkgName]
	if pd == nil || pd.BuildDir == "" {
		return ""
	}
	if currentPkg != "" && !samePkg {
		if err := checkPackageVisibility(s.rc.ctx, currentPkg, pkgName); err != nil {
			panic(&api.BuildScriptError{Package: currentPkg, Op: "DepBuildDir", Err: err})
		}
	}
	var pkgTargets map[string]*api.Target
	if samePkg && currentCtx != nil {
		pkgTargets = currentCtx.GetTargets()
	} else {
		pkgTargets = s.resolveDepTargets()[pkgName]
	}
	if targetName == "" {
		if len(pkgTargets) == 1 {
			for name := range pkgTargets {
				targetName = name
			}
		}
	}
	if targetName == "" || pkgTargets[targetName] == nil {
		return ""
	}
	return pd.BuildDir
}

func (s *declareStage) computeDepOutputFor(currentPkg string, currentCtx *api.BuildContext, depRef string) string {
	ref := build.ParseDependencyRef(depRef)
	var pkgName, targetName string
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
		// Bare target name refers to a same-package target if declared.
		pkgName = currentPkg
		targetName = ref.Package
		samePkg = true
	}

	if pkgName == "" {
		return ""
	}
	pd := s.source.pkgDirs[pkgName]
	if pd == nil {
		return ""
	}
	if currentPkg != "" && !samePkg {
		if err := checkPackageVisibility(s.rc.ctx, currentPkg, pkgName); err != nil {
			panic(&api.BuildScriptError{Package: currentPkg, Op: "DepOutput", Err: err})
		}
	}

	var pkgTargets map[string]*api.Target
	if samePkg && currentCtx != nil {
		pkgTargets = currentCtx.GetTargets()
	} else {
		pkgTargets = s.resolveDepTargets()[pkgName]
	}
	if targetName == "" {
		if len(pkgTargets) == 1 {
			for name := range pkgTargets {
				targetName = name
			}
		}
	}
	if targetName == "" {
		return ""
	}
	target := pkgTargets[targetName]
	if target == nil {
		return ""
	}
	platform := s.rc.cfg.Platform
	if node := s.rc.ctx.DepGraph.Packages[pkgName]; node != nil && node.Pkg != nil && node.Pkg.TargetOS() != "" {
		platform.OS = node.Pkg.TargetOS()
	}
	if target.Kind() == api.TargetVoid {
		out, err := resolveTargetOutputPath(target, "", pd.SourceDir, pd.BuildDir, platform.OSOrHost())
		if err != nil {
			return ""
		}
		return out
	}
	if pd.BuildDir != "" {
		filename := api.TargetFilename(target.Kind(), targetName, platform.OSOrHost())
		return filepath.Join(pd.BuildDir, filename)
	}
	return ""
}

func (s *declareStage) resolveTargetOutput(currentPkg string, currentCtx *api.BuildContext, rawRef, outputName string) (string, error) {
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
	if node := s.rc.ctx.DepGraph.Packages[pkgName]; node != nil && node.Pkg != nil && node.Pkg.TargetOS() != "" {
		platform.OS = node.Pkg.TargetOS()
	}
	return resolveTargetOutputPath(target, outputName, pd.SourceDir, pd.BuildDir, platform.OSOrHost())
}

func resolveDryRunTargetOutput(ctx *RuntimeContext, currentPkg string, currentCtx *api.BuildContext, knownTargets map[string]map[string]*api.Target, rawRef, outputName string) (string, error) {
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
			return fmt.Errorf("target %q has no named output %q", target.Name(), outputName)
		}
		return nil
	}
	if target.Kind() != api.TargetVoid {
		return nil
	}
	outs := target.Outputs()
	if len(outs) == 0 {
		return fmt.Errorf("TargetVoid %q declares no outputs; call AddOutputs/AddNamedOutput or pass a named output", target.Name())
	}
	if len(outs) > 1 {
		return fmt.Errorf("TargetVoid %q declares %d outputs; pass an explicit output name", target.Name(), len(outs))
	}
	return nil
}
