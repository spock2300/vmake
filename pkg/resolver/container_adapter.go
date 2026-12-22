package resolver

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/repo"
)

func (r *Resolver) buildSourceLink(linkPath string, native bool) (*buildscript.SourceLink, error) {
	linkCommit, err := repo.GetCurrentCommitContext(r.ctx, linkPath)
	if err != nil {
		return nil, fmt.Errorf("read linked source %s: %w", linkPath, err)
	}
	return &buildscript.SourceLink{
		Path:        linkPath,
		Commit:      linkCommit,
		Native:      native,
		LocalSource: true,
	}, nil
}

func (r *Resolver) resolveExternalContainer(caller *ContainerNode, containerID string, constraints []string) (*ContainerNode, error) {
	if !strings.Contains(containerID, "/") {
		if r.repoMgr == nil {
			return nil, fmt.Errorf("resolve container %s: no repository manager configured", containerID)
		}
		return r.resolveRegistryContainer(containerID)
	}
	repoName, modName, _ := api.SplitPackageRef(containerID)
	if r.repoMgr != nil && r.repoMgr.Exists(repoName) {
		if err := r.lockRepo(repoName); err != nil {
			return nil, err
		}
		if !r.repoMgr.IsNative(repoName) {
			return nil, fmt.Errorf("container %q: repository %q is a registry repository, not a native repository; declare %q in vmake.json \"modules\" and put package version constraints in \"sources\"", containerID, repoName, repoName)
		}
		return r.resolveNativeContainer(containerID, repoName, modName, constraints)
	}
	if tmpl := r.manifestNativeRepoURL(caller, repoName); tmpl != "" {
		return r.resolveNativeContainerWithURL(containerID, repoName, modName, tmpl, tmpl, constraints)
	}
	if r.repoMgr == nil {
		return nil, fmt.Errorf("resolve container %s: no repository manager configured", containerID)
	}
	return nil, r.missingSource(fmt.Errorf("repository '%s' not found (for container %s); register it with 'vmake repo add --native %s <url>' or declare it under \"repos\" in vmake.json", repoName, containerID, repoName))
}

func (r *Resolver) loadContainerPackageSource(container *ContainerNode, pkgID, relPath string) (*buildscript.Source, error) {
	switch container.Kind {
	case SourceKindLocal:
		src, err := buildscript.LoadPackageSource(container.Dir, api.LocalContainerID, relPath, api.SourceLocal)
		if err != nil {
			return nil, fmt.Errorf("find %s: %w", pkgID, err)
		}
		return src, nil
	case SourceKindRegistry:
		if relPath == "" {
			return nil, fmt.Errorf("registry container %s requires a package name (<repo>/<pkg>)", container.ID)
		}
		buildGo, err := r.repoMgr.FindPackageGo(container.Repo, relPath)
		if err != nil {
			return nil, r.missingSource(fmt.Errorf("find %s: %w", pkgID, err))
		}
		dir := filepath.Dir(buildGo)
		scriptOpts, err := buildscript.DetectScriptOptions(dir, container.Dir)
		if err != nil {
			return nil, err
		}
		src := buildscript.NewSource(pkgID, buildGo, dir, api.SourceRemote)
		src.Container = container.ID
		src.RelPath = relPath
		src.Repo = container.Repo
		src.Commit = container.Commit
		src.Script = scriptOpts
		if linkPath, linked := r.sourceLink(pkgID); linked {
			link, err := r.buildSourceLink(linkPath, false)
			if err != nil {
				return nil, err
			}
			src.Link = link
		}
		return src, nil
	case SourceKindNative:
		origin := api.SourceRemote
		if container.IsLocalPath() && !container.DeclaredByRemote {
			origin = api.SourceLocal
		}
		src, err := buildscript.LoadPackageSource(container.Dir, container.ID, relPath, origin)
		if err != nil {
			if relPath == "" && errors.Is(err, buildscript.ErrMissingBuildScript) {
				return nil, r.missingSource(fmt.Errorf("container %s has no root build.go (in %s); require a concrete package path like %s/<path>", container.ID, container.Dir, container.ID))
			}
			return nil, fmt.Errorf("find %s in container %s: %w", pkgID, container.ID, err)
		}
		if origin == api.SourceRemote {
			if _, escaped, err := resolveContainedDir(container.Dir, src.Dir); err != nil || escaped {
				return nil, fmt.Errorf("package %s directory escapes container %s", pkgID, container.ID)
			}
			if _, escaped, err := resolveContainedPath(container.Dir, src.Path); err != nil || escaped {
				return nil, fmt.Errorf("package %s build.go escapes container %s", pkgID, container.ID)
			}
		}
		src.Name = pkgID
		src.Repo = container.Repo
		src.RepoURL = container.RepoURL
		src.URL = container.URL
		src.Commit = container.Commit
		if container.Link != nil {
			src.Link = &buildscript.SourceLink{
				Path:        src.Dir,
				Commit:      container.Link.Commit,
				Native:      true,
				LocalSource: true,
			}
		}
		return src, nil
	default:
		return nil, fmt.Errorf("unsupported container kind %q for %s", container.Kind, container.ID)
	}
}

func (r *Resolver) LoadExportedPackageSource(containerID, pkgID string) (*buildscript.Source, error) {
	if r == nil || r.graph == nil {
		return nil, fmt.Errorf("dependency graph unavailable")
	}
	c := r.graph.Containers[containerID]
	if c == nil || c.Manifest == nil {
		return nil, fmt.Errorf("container %q not found", containerID)
	}
	expKey := "."
	if pkgID != containerID {
		expKey = strings.TrimPrefix(pkgID, containerID+"/")
	}
	relPath, ok := c.Manifest.ResolveExport(expKey)
	if !ok {
		return nil, fmt.Errorf("package %q is not exported by %q", pkgID, containerID)
	}
	src, err := r.loadContainerPackageSource(c, pkgID, relPath)
	if err != nil {
		return nil, err
	}
	if len(c.Manifest.ScriptImports()) > 0 || (c.Manifest.Script != nil && strings.TrimSpace(c.Manifest.Script.Module) != "") {
		mods := make(map[string]buildscript.ScriptModuleInfo)
		queue := []*ContainerNode{c}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			if cur == nil || cur.Manifest == nil {
				continue
			}
			if _, seen := mods[cur.ID]; seen {
				continue
			}
			info, err := scriptModuleInfoForContainer(cur)
			if err != nil {
				return nil, err
			}
			mods[cur.ID] = info
			for _, impID := range cur.Manifest.ScriptImports() {
				if next := r.graph.Containers[impID]; next != nil {
					queue = append(queue, next)
				}
			}
		}
		if len(mods) > 0 {
			src.Script.ContainerModules = mods
		}
	}
	return src, nil
}

func (r *Resolver) finalizePackageLink(container *ContainerNode, pkgID string, src *buildscript.Source, pkg *api.Package) error {
	switch container.Kind {
	case SourceKindLocal:
		pkgLinkPath, pkgLinked := r.sourceLink(pkgID)
		if !pkgLinked {
			return nil
		}
		if pkg == nil || len(pkg.GitURLs()) == 0 {
			return fmt.Errorf("local package %s does not declare SetGit and cannot be linked", pkgID)
		}
		link, err := r.buildSourceLink(pkgLinkPath, false)
		if err != nil {
			return err
		}
		src.Link = link
	case SourceKindNative:
		hasOwnGit := pkg != nil && len(pkg.GitURLs()) > 0
		pkgLinkPath, pkgLinked := r.sourceLink(pkgID)
		if pkgID == container.ID {
			pkgLinked = false
		}
		if hasOwnGit {
			if pkgLinked {
				link, err := r.buildSourceLink(pkgLinkPath, container.Link != nil)
				if err != nil {
					return err
				}
				src.Link = link
			} else if container.Link != nil {
				src.Link = &buildscript.SourceLink{
					Path:        src.Dir,
					Commit:      container.Link.Commit,
					Native:      true,
					LocalSource: false,
				}
			}
		} else if pkgLinked {
			return fmt.Errorf("package %s does not declare SetGit; link its container %s instead", pkgID, container.ID)
		}
	}
	return nil
}
