package build

import (
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
)

func stripDotSlashBeforeAbs(path string) string {
	if !strings.HasPrefix(path, "./") && !strings.HasPrefix(path, `.\`) {
		return path
	}
	rest := path[2:]
	if filepath.IsAbs(rest) || strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, `\`) ||
		(len(rest) >= 3 && rest[1] == ':' && (rest[2] == '/' || rest[2] == '\\')) {
		return rest
	}
	return path
}

func resolvePostLinkOutputPath(template, sourceDir, buildDir, outputPath string) string {
	if buildDir == "" && outputPath != "" {
		buildDir = filepath.Dir(resolveWorkPath(sourceDir, outputPath))
	}
	if strings.Contains(template, "{output}") {
		expanded := stripDotSlashBeforeAbs(strings.ReplaceAll(template, "{output}", outputPath))
		expanded = expandBuildDirToken(buildDir, expanded)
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
	args, err := expandPostLinkArgsHost(runtime.GOOS, templates, sourceDir, outputPath)
	if err != nil {
		return nil
	}
	return args
}

func expandPostLinkArgsHost(hostOS string, templates []string, sourceDir, outputPath string) ([]string, error) {
	buildDir := ""
	if outputPath != "" {
		buildDir = filepath.Dir(resolveWorkPath(sourceDir, outputPath))
	}
	outArg, err := checkedCommandPathFor(hostOS, sourceDir, outputPath, "post-link {output}")
	if err != nil {
		return nil, err
	}
	args := make([]string, len(templates))
	for index, template := range templates {
		flagPrefix := ""
		body := template
		if flag, val, ok := strings.Cut(template, "="); ok && strings.HasPrefix(flag, "-") {
			flagPrefix = flag + "="
			body = val
		}
		switch {
		case strings.Contains(body, "{output}"):
			fsPath := expandBuildDirToken(buildDir, stripDotSlashBeforeAbs(strings.ReplaceAll(body, "{output}", outputPath)))
			if _, err := checkedCommandPathFor(hostOS, sourceDir, fsPath, "post-link"); err != nil {
				return nil, err
			}
			cliBody := stripDotSlashBeforeAbs(strings.ReplaceAll(body, "{output}", outArg))
			if strings.Contains(filepath.ToSlash(cliBody), api.BindBuildDirToken()) {
				cliBody = expandBuildDirToken(commandPathFor(hostOS, sourceDir, buildDir), cliBody)
			}
			args[index] = flagPrefix + cliBody
		case strings.Contains(filepath.ToSlash(body), api.BindBuildDirToken()):
			fsPath := expandBuildDirToken(buildDir, body)
			cliBody, err := checkedCommandPathFor(hostOS, sourceDir, fsPath, "post-link")
			if err != nil {
				return nil, err
			}
			args[index] = flagPrefix + cliBody
		default:
			args[index] = template
		}
	}
	return args, nil
}
