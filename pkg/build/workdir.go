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

func parseTargetOutputToken(token string) (pkgName, targetName, outputName string, ok bool) {
	if !strings.HasPrefix(token, api.BindTargetOutputTokenPrefix()) || !strings.HasSuffix(token, ")") {
		return "", "", "", false
	}
	inner := token[len(api.BindTargetOutputTokenPrefix()) : len(token)-1]
	targetRef, outName, _ := strings.Cut(inner, "#")
	ref := ParseDependencyRef(targetRef)
	if !ref.HasTarget || ref.Package == "" || ref.Target == "" {
		return "", "", "", false
	}
	return ref.Package, ref.Target, outName, true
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
		primaryPath = resolveWorkPath(sourceDir, filepath.Join(buildDir, targetFilename(target.Kind(), target.Name(), targetOS)))
	}
	if outputName != "" {
		named := target.NamedOutputs()
		rawPath, ok := named[outputName]
		if !ok {
			return "", fmt.Errorf("target %q has no named output %q", target.Name(), outputName)
		}
		if primaryPath != "" {
			rawPath = strings.ReplaceAll(rawPath, "{output}", primaryPath)
		}
		return filepath.Clean(resolvePkgPath(sourceDir, buildDir, rawPath)), nil
	}
	if target.Kind() != api.TargetVoid {
		return filepath.Clean(primaryPath), nil
	}
	outs := target.Outputs()
	if len(outs) == 0 {
		return "", fmt.Errorf("TargetVoid %q declares no outputs; call AddOutputs/AddNamedOutput or pass a named output", target.Name())
	}
	if len(outs) > 1 {
		return "", fmt.Errorf("TargetVoid %q declares %d outputs; pass an explicit output name", target.Name(), len(outs))
	}
	return filepath.Clean(resolvePkgPath(sourceDir, buildDir, outs[0])), nil
}
