package build

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
)

func resolveWorkPath(workDir, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(workDir, path)
}

func expandBuildDirToken(buildDir, path string) string {
	if buildDir == "" || path == "" {
		return path
	}
	slashed := filepath.ToSlash(path)
	if slashed == api.BindBuildDirToken() {
		return buildDir
	}
	prefix := api.BindBuildDirToken() + "/"
	if strings.HasPrefix(slashed, prefix) {
		return filepath.Join(buildDir, filepath.FromSlash(strings.TrimPrefix(slashed, prefix)))
	}
	return path
}

func resolvePkgPath(sourceDir, buildDir, path string) string {
	if path == "" {
		return ""
	}
	if strings.HasPrefix(path, api.BindTargetOutputTokenPrefix()) {
		return path
	}
	return resolveWorkPath(sourceDir, expandBuildDirToken(buildDir, path))
}

func resolveOutputPath(sourceDir, buildDir, path string) string {
	if path == "" || strings.HasPrefix(path, api.BindTargetOutputTokenPrefix()) {
		return path
	}
	expanded := expandBuildDirToken(buildDir, path)
	if filepath.IsAbs(expanded) || strings.HasPrefix(filepath.ToSlash(expanded), api.BindBuildDirToken()) {
		return expanded
	}
	if buildDir != "" {
		return filepath.Join(buildDir, filepath.FromSlash(expanded))
	}
	return resolveWorkPath(sourceDir, expanded)
}

func FormatTargetOutputToken(canonicalPkg, targetName, outputName string) string {
	if outputName != "" {
		return api.BindTargetOutputTokenPrefix() + canonicalPkg + ":" + targetName + "#" + outputName + ")"
	}
	return api.BindTargetOutputTokenPrefix() + canonicalPkg + ":" + targetName + ")"
}

func FormatCrossUnitTargetOutputToken(unitName, canonicalPkg, targetName, outputName string) string {
	return FormatTargetOutputToken("@"+unitName+":"+canonicalPkg, targetName, outputName)
}

func splitTargetOutputToken(token string) (targetRef, outName string, ok bool) {
	if !strings.HasPrefix(token, api.BindTargetOutputTokenPrefix()) || !strings.HasSuffix(token, ")") {
		return "", "", false
	}
	inner := token[len(api.BindTargetOutputTokenPrefix()) : len(token)-1]
	targetRef, outName, _ = strings.Cut(inner, "#")
	return targetRef, outName, true
}

func parseTargetOutputToken(token string) (pkgName, targetName, outputName string, ok bool) {
	targetRef, outName, valid := splitTargetOutputToken(token)
	if !valid || strings.HasPrefix(targetRef, "@") {
		return "", "", "", false
	}
	ref := ParseDependencyRef(targetRef)
	if !ref.HasTarget || ref.Package == "" || ref.Target == "" {
		return "", "", "", false
	}
	return ref.Package, ref.Target, outName, true
}

func parseTargetOutputOwner(raw string) (pkgName string, crossUnit bool, ok bool) {
	targetRef, _, valid := splitTargetOutputToken(raw)
	if !valid {
		return "", false, false
	}
	if strings.HasPrefix(targetRef, "@") {
		parsed, err := api.ParseCrossUnitOutputRef(targetRef)
		if err != nil || parsed == nil {
			return "", true, true
		}
		return parsed.Pkg, true, true
	}
	pkg, _, _, ok := parseTargetOutputToken(raw)
	return pkg, false, ok
}

func SelectTargetOutput(target *api.Target, outputName string) (string, error) {
	path, _, err := api.BindSelectTargetOutput(target, outputName)
	return path, err
}

func ResolveTargetOutputPath(target *api.Target, outputName, sourceDir, buildDir, targetOS string) (string, error) {
	if target == nil {
		return "", fmt.Errorf("target is nil")
	}
	rawPath, postLink, err := api.BindSelectTargetOutput(target, outputName)
	if err != nil {
		return "", err
	}
	if target.Kind() != api.TargetVoid || (postLink && strings.Contains(rawPath, "{output}")) {
		if buildDir == "" {
			return "", fmt.Errorf("build directory is not available for target %q", target.Name())
		}
		if buildDir != api.BindBuildDirToken() && !filepath.IsAbs(buildDir) {
			return "", fmt.Errorf("target %s: build directory %q is not absolute", target.Name(), buildDir)
		}
		info := PkgInfo{PkgDirs: api.PkgDirs{RecipeDir: sourceDir, BuildDir: buildDir}}
		_, primary := primaryPlacement(target, &info, targetOS)
		if outputName == "" {
			return primary, nil
		}
		return resolvePostLinkOutputPath(rawPath, sourceDir, buildDir, primary), nil
	}
	if buildDir == api.BindBuildDirToken() && strings.HasPrefix(filepath.ToSlash(rawPath), buildDir+"/") {
		return filepath.Clean(rawPath), nil
	}
	return filepath.Clean(resolveOutputPath(sourceDir, buildDir, rawPath)), nil
}
