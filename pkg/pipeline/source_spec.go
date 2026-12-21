package pipeline

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/repo"
	"github.com/spock2300/vmake/pkg/resolver"
)

func (ctx *RuntimeContext) sourceStore() *repo.SourceStore {
	if ctx == nil || ctx.Paths == nil {
		return nil
	}
	return repo.NewSourceStore(ctx.Paths.DepsDir, ctx.Paths.CacheDir).
		WithSession(ctx.Locks).
		WithContext(ctx.Context)
}

func (s *sourceStage) sourceStore() *repo.SourceStore {
	if s == nil || s.rc == nil {
		return nil
	}
	return s.rc.ctx.sourceStore()
}

func isLocalSourceLink(node *resolver.PackageNode) bool {
	return node != nil && node.Source != nil && node.Source.Link != nil && node.Source.Link.LocalSource
}

func nativeContainerFor(ctx *RuntimeContext, name string, node *resolver.PackageNode) (string, *resolver.ContainerNode, bool) {
	containerID := node.Container
	if containerID == "" {
		containerID = name
	}
	var c *resolver.ContainerNode
	if ctx != nil && ctx.DepGraph != nil {
		c = ctx.DepGraph.Containers[containerID]
	}
	inPlace := (c != nil && (c.IsLinked() || c.IsLocalPath())) || (node.Source.Link != nil && node.Source.Link.Native)
	return containerID, c, inPlace
}

func linkedInPlaceSpec(key string, link *buildscript.SourceLink) repo.SourceSpec {
	return repo.SourceSpec{
		Kind:    repo.SourceSpecInPlace,
		Key:     key,
		InPlace: link.Path,
		Commit:  link.Commit,
	}
}

// packageRecipeDir returns the directory containing build.go for a package.
// RecipeDir is orthogonal to SourceSpec: even when a package's upstream source
// is materialized in SourceStore or linked elsewhere, its recipe lives here.
func packageRecipeDir(ctx *RuntimeContext, name string, node *resolver.PackageNode) string {
	if node == nil || node.Source == nil {
		return ""
	}
	if node.IsLocal() {
		return node.Source.Dir
	}
	if node.IsNative() {
		containerID, _, inPlace := nativeContainerFor(ctx, name, node)
		if inPlace {
			return node.Source.Dir
		}
		store := ctx.sourceStore()
		if store == nil {
			return node.Source.Dir
		}
		base := store.SourceDir(containerID)
		if node.RelPath == "" {
			return base
		}
		return filepath.Join(base, filepath.FromSlash(node.RelPath))
	}
	// Registry package: build.go lives in the registry wrapper, while the
	// package working directory is the linked or materialized upstream source.
	if isLocalSourceLink(node) {
		return node.Source.Link.Path
	}
	if store := ctx.sourceStore(); store != nil {
		return store.SourceDir(name)
	}
	return node.Source.Dir
}

// packageSourceSpec returns the orthogonal SourceSpec (InPlace or Git) for a
// resolved package node. Linked packages, plain local packages, and non-own-Git
// native members inside linked/path containers all resolve to InPlace.
func packageSourceSpec(ctx *RuntimeContext, name string, node *resolver.PackageNode) repo.SourceSpec {
	if node == nil || node.Source == nil {
		return repo.SourceSpec{}
	}
	if node.HasOwnGit() {
		if isLocalSourceLink(node) {
			return linkedInPlaceSpec(name, node.Source.Link)
		}
		key := name
		if node.IsNative() {
			key = repo.NativeMemberSourceKey(name)
		}
		return repo.SourceSpec{
			Kind:       repo.SourceSpecGit,
			Key:        key,
			URLs:       node.Pkg.GitURLs(),
			Submodules: node.Pkg.Submodules(),
		}
	}
	if node.IsLocal() {
		return repo.SourceSpec{
			Kind:    repo.SourceSpecInPlace,
			Key:     name,
			InPlace: node.Source.Dir,
		}
	}
	if node.IsNative() {
		containerID, c, inPlace := nativeContainerFor(ctx, name, node)
		if inPlace {
			commit := ""
			if c != nil && c.IsLinked() {
				commit = c.Link.Commit
			} else if c != nil && c.IsLocalPath() {
				commit = c.Commit
			}
			return repo.SourceSpec{
				Kind:    repo.SourceSpecInPlace,
				Key:     containerID,
				InPlace: node.Source.Dir,
				Commit:  commit,
			}
		}
		return repo.SourceSpec{
			Kind: repo.SourceSpecGit,
			Key:  containerID,
		}
	}
	// Registry package without SetGit (e.g. linked directly).
	if isLocalSourceLink(node) {
		return linkedInPlaceSpec(name, node.Source.Link)
	}
	return repo.SourceSpec{
		Kind: repo.SourceSpecGit,
		Key:  name,
	}
}

// packageSourceTree returns the expected source directory on disk for a package
// without materializing anything.
func packageSourceTree(ctx *RuntimeContext, name string, node *resolver.PackageNode) string {
	spec := packageSourceSpec(ctx, name, node)
	if spec.Kind == repo.SourceSpecInPlace {
		return spec.InPlace
	}
	store := ctx.sourceStore()
	if store == nil {
		return ""
	}
	dir := store.SourceDir(spec.Key)
	if !node.HasOwnGit() && node.IsNative() && node.RelPath != "" {
		return filepath.Join(dir, filepath.FromSlash(node.RelPath))
	}
	return dir
}

// packageTreeKey returns the SourceStore key owning state.json and patches for
// a package, or "" when the package source is user-managed (InPlace).
func packageTreeKey(ctx *RuntimeContext, name string, node *resolver.PackageNode) string {
	spec := packageSourceSpec(ctx, name, node)
	if spec.Kind != repo.SourceSpecGit {
		return ""
	}
	return spec.Key
}

// resolveDiskSourceKey resolves a package reference (including container export
// aliases) to its canonical SourceStore key without requiring a full graph.
func resolveDiskSourceKey(projectDir, depsDir, name string) (string, error) {
	if err := api.ValidatePackageRef(name); err != nil {
		return "", fmt.Errorf("invalid package reference %q: %w", name, err)
	}
	if api.IsLocalPackageID(name) {
		return name, nil
	}
	repoName, rest, ok := api.SplitPackageRef(name)
	if !ok || repoName == "" || rest == "" {
		return "", fmt.Errorf("invalid package reference %q", name)
	}
	mod, member, hasMember := strings.Cut(rest, "/")
	if !hasMember {
		return name, nil
	}
	containerID := repoName + "/" + mod
	internal := strings.Trim(filepath.ToSlash(member), "/")
	if !filepath.IsLocal(filepath.FromSlash(internal)) {
		return "", fmt.Errorf("package %s member path escapes its container: %s", name, member)
	}
	// Resolve container export alias if a manifest is available locally or in SourceStore.
	var candidates []string
	if projectDir != "" {
		if local, err := config.LoadLocal(projectDir); err == nil {
			if linkPath := local.Links[containerID]; linkPath != "" {
				if !filepath.IsAbs(linkPath) {
					linkPath = filepath.Join(projectDir, linkPath)
				}
				candidates = append(candidates, linkPath)
			}
		}
		if manifest, _, err := buildscript.LoadManifest(projectDir); err == nil && manifest != nil {
			if spec, ok := manifest.Modules[containerID]; ok && strings.TrimSpace(spec.Path) != "" {
				dir := filepath.FromSlash(strings.TrimSpace(spec.Path))
				if !filepath.IsAbs(dir) {
					dir = filepath.Join(projectDir, dir)
				}
				candidates = append(candidates, dir)
			}
		}
	}
	if depsDir != "" {
		candidates = append(candidates, repo.NewSourceStore(depsDir, "").SourceDir(containerID))
	}
	for _, dir := range candidates {
		manifest, found, err := buildscript.LoadContainerManifest(dir)
		if err != nil || !found || manifest == nil || !manifest.HasExports() {
			continue
		}
		if rel, ok := manifest.ResolveExport(internal); ok && rel != "" {
			return containerID + "/" + rel, nil
		}
		break
	}
	return containerID + "/" + internal, nil
}

// CleanPackage releases one package's outputs and, when all is set, its source tree.
func CleanPackage(projectDir, depsDir, name string, all bool) error {
	key, err := resolveDiskSourceKey(projectDir, depsDir, name)
	if err != nil {
		return err
	}
	store := repo.NewSourceStore(depsDir, "")
	if all {
		return store.Release(key, repo.ReleaseAll)
	}
	return store.Release(key, repo.ReleaseOutputs)
}

// ReleasePackageSource removes materialized source and state.json for name
// while keeping per-build outputs and sibling sources.
func ReleasePackageSource(projectDir string, store *repo.SourceStore, name string) error {
	if store == nil {
		return fmt.Errorf("release %s: source store is required", name)
	}
	key, err := resolveDiskSourceKey(projectDir, store.DepDir(), name)
	if err != nil {
		return err
	}
	return store.Release(key, repo.ReleaseSource)
}
