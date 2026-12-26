package build

import (
	"path/filepath"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
)

func resolvePostLinkOutputPath(template, sourceDir, buildDir, outputPath string) string {
	if buildDir == "" && outputPath != "" {
		buildDir = filepath.Dir(resolveWorkPath(sourceDir, outputPath))
	}
	if strings.Contains(template, "{output}") {
		expanded := expandPostLinkArgs([]string{template}, sourceDir, outputPath)[0]
		if buildDir == api.BindBuildDirToken() && strings.HasPrefix(filepath.ToSlash(expanded), buildDir+"/") {
			return filepath.Clean(expanded)
		}
		return filepath.Clean(resolveWorkPath(sourceDir, expanded))
	}
	expanded := expandBuildDirToken(buildDir, template)
	if buildDir == api.BindBuildDirToken() && strings.HasPrefix(filepath.ToSlash(expanded), buildDir+"/") {
		return filepath.Clean(expanded)
	}
	return filepath.Clean(resolveOutputPath(sourceDir, buildDir, expanded))
}

func postLinkOutputPaths(target *api.Target, sourceDir, outputPath string) []string {
	absOutput := filepath.Clean(resolveWorkPath(sourceDir, outputPath))
	buildDir := ""
	if outputPath != "" {
		buildDir = filepath.Dir(absOutput)
	}
	var paths []string
	for _, tmpl := range api.BindTargetPostLinkOutputs(target) {
		path := resolvePostLinkOutputPath(tmpl, sourceDir, buildDir, outputPath)
		if path != absOutput {
			paths = append(paths, path)
		}
	}
	return unique(paths)
}

func expandPostLinkArgs(templates []string, sourceDir, outputPath string) []string {
	buildDir := ""
	if outputPath != "" {
		buildDir = filepath.Dir(outputPath)
	}
	outputPath = commandPath(sourceDir, outputPath)
	args := make([]string, len(templates))
	for index, template := range templates {
		expanded := strings.ReplaceAll(template, "{output}", outputPath)
		if flag, val, ok := strings.Cut(expanded, "="); ok && strings.HasPrefix(flag, "-") {
			args[index] = flag + "=" + expandBuildDirToken(buildDir, val)
		} else {
			args[index] = expandBuildDirToken(buildDir, expanded)
		}
	}
	return args
}
