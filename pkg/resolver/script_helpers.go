package resolver

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spock2300/vmake/pkg/buildscript"
)

func (r *Resolver) preResolveScriptImports(
	callerContainer *ContainerNode,
	pkgID string,
	src *buildscript.Source,
	knownConstraints map[string][]string,
) (*constraintRestart, error) {
	if callerContainer == nil || src == nil || src.Dir == "" {
		return nil, nil
	}
	scriptImports := callerContainer.Manifest.ScriptImports()
	if len(scriptImports) == 0 {
		return nil, nil
	}
	hasExternal, err := buildscript.HasUnresolvedExternalImports(src.Dir, src.Script.ModulePath)
	if err != nil {
		return nil, fmt.Errorf("scan imports for %s: %w", pkgID, err)
	}
	if !hasExternal {
		return nil, nil
	}

	modules := make(map[string]buildscript.ScriptModuleInfo)
	ownInfo, err := scriptModuleInfoForContainer(callerContainer)
	if err != nil {
		return nil, err
	}
	if ownInfo.ModulePath == "" {
		ownInfo.ModulePath = src.Script.ModulePath
	}
	if ownInfo.ModuleRoot == "" {
		ownInfo.ModuleRoot = src.Script.ModuleRoot
	}
	modules[callerContainer.ID] = ownInfo

	visitedContainers := map[string]bool{callerContainer.ID: true}
	queue := []*ContainerNode{callerContainer}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]

		for _, targetCID := range cur.Manifest.ScriptImports() {
			depContainer, restart, err := r.ensureScriptImportContainer(cur, targetCID, pkgID, knownConstraints)
			if err != nil || restart != nil {
				return restart, err
			}
			if _, exists := modules[depContainer.ID]; !exists {
				info, err := scriptModuleInfoForContainer(depContainer)
				if err != nil {
					return nil, err
				}
				modules[depContainer.ID] = info
			}
			if !visitedContainers[depContainer.ID] {
				visitedContainers[depContainer.ID] = true
				if len(depContainer.Manifest.ScriptImports()) > 0 {
					queue = append(queue, depContainer)
				}
			}
		}
	}

	src.Script.ContainerModules = modules
	return nil, nil
}

func (r *Resolver) ensureScriptImportContainer(
	callerContainer *ContainerNode,
	targetContainerID string,
	requirer string,
	knownConstraints map[string][]string,
) (*ContainerNode, *constraintRestart, error) {
	if callerContainer == nil || callerContainer.Manifest == nil {
		return nil, nil, fmt.Errorf("container %s has no manifest for script import %s", callerContainer.ID, targetContainerID)
	}
	rawSpec, ok := callerContainer.Manifest.Modules[targetContainerID]
	if !ok {
		return nil, nil, fmt.Errorf("container %s script.imports entry %q is not declared in \"modules\"", callerContainer.ID, targetContainerID)
	}
	spec := buildscript.ModuleSpec{
		Version: strings.TrimSpace(rawSpec.Version),
		Path:    strings.TrimSpace(rawSpec.Path),
	}
	if spec.Path != "" {
		c, err := r.ensureLocalPathContainer(callerContainer, targetContainerID, spec.Path)
		return c, nil, err
	}
	return r.ensureContainer(callerContainer, targetContainerID, normalizeConstraint(spec.Version), requirer, knownConstraints)
}

func scriptModuleInfoForContainer(c *ContainerNode) (buildscript.ScriptModuleInfo, error) {
	info := buildscript.ScriptModuleInfo{
		ContainerID:   c.ID,
		Exports:       c.Manifest.ScriptExports(),
		Imports:       c.Manifest.ScriptImports(),
		Repo:          c.Repo,
		RepoURL:       c.RepoURL,
		RequiresTrust: !c.IsLocal() && !c.IsLinked() && (!c.IsLocalPath() || c.DeclaredByRemote),
	}
	if c.Manifest == nil || c.Manifest.Script == nil || strings.TrimSpace(c.Manifest.Script.Module) == "" {
		return info, nil
	}
	opts, err := buildscript.DetectScriptOptions(c.Dir, c.Dir)
	if err != nil {
		return buildscript.ScriptModuleInfo{}, fmt.Errorf("container %s script config: %w", c.ID, err)
	}
	info.ModulePath = opts.ModulePath
	info.ModuleRoot = opts.ModuleRoot
	if info.ModuleRoot == "" {
		info.ModuleRoot = filepath.Clean(c.Dir)
	}
	return info, nil
}
