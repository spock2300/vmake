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
	if outputName != "" {
		path, ok := target.NamedOutputs()[outputName]
		if !ok {
			return "", api.BindNamedOutputNotFoundError(target.Name(), outputName)
		}
		return path, nil
	}
	if target.Kind() != api.TargetVoid {
		return "", nil
	}
	outs := target.Outputs()
	switch len(outs) {
	case 0:
		return "", api.BindNamedOutputNotFoundError(target.Name(), "")
	case 1:
		return outs[0], nil
	default:
		return "", fmt.Errorf("TargetVoid %q declares %d outputs; pass an explicit output name", target.Name(), len(outs))
	}
}

func ResolveTargetOutputPath(target *api.Target, outputName, sourceDir, buildDir, targetOS string) (string, error) {
	if target == nil {
		return "", fmt.Errorf("target is nil")
	}
	primaryPath := ""
	if target.Kind() != api.TargetVoid {
		if buildDir == "" {
			return "", fmt.Errorf("build directory is not available for target %q", target.Name())
		}
		placement, err := PlacementFor(target, &PkgInfo{PkgDirs: api.PkgDirs{SourceDir: sourceDir, BuildDir: buildDir}}, targetOS)
		if err != nil {
			return "", err
		}
		primaryPath = placement.OutputPath
	}
	rawPath, err := SelectTargetOutput(target, outputName)
	if err != nil {
		return "", err
	}
	if primaryPath != "" {
		if outputName == "" {
			return filepath.Clean(primaryPath), nil
		}
		rawPath = strings.ReplaceAll(rawPath, "{output}", primaryPath)
	}
	return filepath.Clean(resolvePkgPath(sourceDir, buildDir, rawPath)), nil
}
