package buildscript

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	internalfs "github.com/spock2300/vmake/internal/fs"
)

// ScriptModuleInfo describes one container's Go script helper module and its
// declared export/import boundaries.
type ScriptModuleInfo struct {
	ContainerID   string
	ModulePath    string
	ModuleRoot    string
	Exports       []string
	Imports       []string
	Repo          string
	RepoURL       string
	RequiresTrust bool
}

// ScriptOptions describes the local Go import root available to one build
// script. It is bound to a Source, so a remote package can only resolve its
// own checkout and can never see the consuming project's helpers.
type ScriptOptions struct {
	ProjectDir               string
	ModulePath               string
	ModuleRoot               string
	ContainerModules         map[string]ScriptModuleInfo
	ImportedScriptContainers []string
}

// DetectScriptOptions reads script module configuration from the container
// root's vmake.json (stopDir). startDir must reside within stopDir.
func DetectScriptOptions(startDir, stopDir string) (ScriptOptions, error) {
	if startDir == "" {
		return ScriptOptions{}, nil
	}
	start, err := filepath.Abs(startDir)
	if err != nil {
		return ScriptOptions{}, fmt.Errorf("resolve script start dir %s: %w", startDir, err)
	}
	if stopDir == "" {
		stopDir = start
	}
	stop, err := filepath.Abs(stopDir)
	if err != nil {
		return ScriptOptions{}, fmt.Errorf("resolve script root %s: %w", stopDir, err)
	}
	if !internalfs.WithinDir(stop, start) {
		return ScriptOptions{}, fmt.Errorf("script dir %s is outside module root %s", start, stop)
	}

	opts, found, err := readVmakeJSON(filepath.Join(stop, ManifestFileName), stop, stop)
	if err != nil {
		return ScriptOptions{}, err
	}
	if found {
		opts.ProjectDir = stop
		return opts, nil
	}
	return ScriptOptions{ProjectDir: stop}, nil
}

func readVmakeJSON(path, configDir, stop string) (ScriptOptions, bool, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return ScriptOptions{}, false, nil
	}
	if err != nil {
		return ScriptOptions{}, false, fmt.Errorf("read %s: %w", path, err)
	}
	m, err := decodeManifest(path, data, false)
	if err != nil {
		return ScriptOptions{}, false, fmt.Errorf("parse %s: %w", path, err)
	}
	if m.Script == nil {
		return ScriptOptions{}, false, nil
	}
	if strings.TrimSpace(m.Script.Module) == "" && strings.TrimSpace(m.Script.Root) == "" && len(m.Script.Exports) == 0 {
		return ScriptOptions{}, false, nil
	}
	return makeScriptOptions(m.Script.Module, m.Script.Root, configDir, stop)
}

func makeScriptOptions(module, root, configDir, stop string) (ScriptOptions, bool, error) {
	module = strings.TrimSpace(module)
	if module == "" {
		return ScriptOptions{}, false, fmt.Errorf("%s: script.module must not be empty", filepath.Join(configDir, ManifestFileName))
	}
	if !validModulePath(module) {
		return ScriptOptions{}, false, fmt.Errorf("invalid script.module %q", module)
	}
	root = cmp.Or(root, ".")
	if filepath.IsAbs(root) {
		return ScriptOptions{}, false, fmt.Errorf("script.root must be relative, got %q", root)
	}
	moduleRoot := filepath.Join(configDir, filepath.FromSlash(root))
	moduleRoot, err := filepath.Abs(moduleRoot)
	if err != nil {
		return ScriptOptions{}, false, err
	}
	if !internalfs.WithinDir(stop, moduleRoot) {
		return ScriptOptions{}, false, fmt.Errorf("script.root %q leaves %s", root, stop)
	}
	info, err := os.Stat(moduleRoot)
	if err != nil {
		return ScriptOptions{}, false, fmt.Errorf("script.root %q: %w", root, err)
	}
	if !info.IsDir() {
		return ScriptOptions{}, false, fmt.Errorf("script.root %q is not a directory", root)
	}
	realStop, err := filepath.EvalSymlinks(stop)
	if err != nil {
		return ScriptOptions{}, false, fmt.Errorf("resolve module boundary %s: %w", stop, err)
	}
	realRoot, err := filepath.EvalSymlinks(moduleRoot)
	if err != nil {
		return ScriptOptions{}, false, fmt.Errorf("resolve script.root %q: %w", root, err)
	}
	if !internalfs.WithinDir(realStop, realRoot) {
		return ScriptOptions{}, false, fmt.Errorf("script.root %q leaves %s after resolving symlinks", root, stop)
	}
	return ScriptOptions{ModulePath: module, ModuleRoot: moduleRoot}, true, nil
}

func validModulePath(module string) bool {
	if strings.ContainsAny(module, "\\ \t\r\n") || strings.HasPrefix(module, "/") ||
		strings.HasSuffix(module, "/") {
		return false
	}
	for part := range strings.SplitSeq(module, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}
