package pipeline

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/repo"
	"github.com/spock2300/vmake/pkg/resolver"
)

// preparePackageWorkspace points a package at its active source tree,
// materializing it via SourceStore when necessary. No local src symlinks are
// created; RecipeDir and SourceDir remain orthogonal.
func (s *sourceStage) preparePackageWorkspace(name string) error {
	node := s.rc.ctx.DepGraph.Packages[name]
	dirs := s.pkgDirs[name]
	if node == nil || node.Pkg == nil || dirs == nil {
		return nil
	}
	spec := packageSourceSpec(s.rc.ctx, name, node)
	if node.HasOwnGit() && spec.Kind == repo.SourceSpecGit {
		if err := s.selectPackageSourceRoot(name); err != nil {
			return err
		}
	}
	srcDir, err := s.resolveActiveSrcDir(name, node, *dirs, spec)
	if err != nil {
		return err
	}
	if s.srcCodeDirs == nil {
		s.srcCodeDirs = make(map[string]string)
	}
	if srcDir != "" {
		s.srcCodeDirs[name] = srcDir
	}
	return nil
}

func (s *sourceStage) resolveActiveSrcDir(name string, node *resolver.PackageNode, dirs api.PkgDirs, spec repo.SourceSpec) (string, error) {
	current := s.srcCodeDirs[name]
	if !node.HasOwnGit() && !node.IsRegistry() {
		if node.IsLocal() {
			return current, nil
		}
		if current != "" && node.Source != nil {
			return rebaseSourcePath(current, node.Source.Dir, dirs.SourceDir, node.RelPath, node.Source.Dir)
		}
		return dirs.SourceDir, nil
	}
	if spec.Kind == repo.SourceSpecInPlace {
		return spec.InPlace, nil
	}
	if seed := s.sourceSeeds[name]; seed != "" {
		return seed, nil
	}
	return packageSourceTree(s.rc.ctx, name, node), nil
}

func (s *sourceStage) effectiveSrcDir(name string) string {
	if s != nil {
		if dir := s.srcCodeDirs[name]; dir != "" {
			return dir
		}
		if dirs := s.pkgDirs[name]; dirs != nil && dirs.SourceDir != "" {
			return dirs.SourceDir
		}
	}
	return ""
}

// selectPackageSourceRoot materializes the package's own SetGit repository
// (local, registry, or native member) into SourceStore.
func (s *sourceStage) selectPackageSourceRoot(name string) error {
	node := s.rc.ctx.DepGraph.Packages[name]
	if node == nil || !node.HasOwnGit() {
		return nil
	}
	if s.sourceCommits[name] != "" {
		return nil
	}
	spec, err := s.sourceSpecFor(name, node)
	if err != nil {
		return err
	}
	handle, err := s.materializeSource(spec)
	if err != nil {
		return err
	}
	s.sourceSeeds[name] = handle.Dir
	s.sourceCommits[name] = handle.Commit
	s.sourceVersions[name] = spec.Version
	return nil
}

func (s *sourceStage) resolvePackageSourceVersion(name string, node *resolver.PackageNode) (string, string, string, error) {
	return resolvePackageSourceVersion(s.rc.ctx, name, node)
}

func resolvePackageSourceVersion(ctx *RuntimeContext, name string, node *resolver.PackageNode) (string, string, string, error) {
	if node == nil || !node.HasOwnGit() {
		return "", "", "", nil
	}
	decision := ctx.lockQuery().Sources().Decide(name, "", "")
	if decision.Provenance == resolver.ProvenanceTargetCommit {
		return "", decision.Commit, decision.Commit, nil
	}

	commitConstraint, semverConstraints, err := resolver.SplitConstraints(name, node.Constraints)
	if err != nil {
		return "", "", "", err
	}

	versions := api.BindPackageVersions(node.Pkg)
	if len(versions) == 0 {
		if decision.Provenance == resolver.ProvenanceTargetVersion || decision.Provenance == resolver.ProvenanceConfigPin {
			return "", "", "", fmt.Errorf("package %s declares no versions; specify a 40-character commit SHA instead of %q", name, decision.Version)
		}
		if decision.Provenance == resolver.ProvenanceLock && decision.Version == "" && decision.Commit != "" {
			return "", decision.Commit, decision.Commit, nil
		}
		if commitConstraint != "" {
			return "", commitConstraint, commitConstraint, nil
		}
		return "", "", "", nil
	}

	pin := ""
	switch decision.Provenance {
	case resolver.ProvenanceTargetVersion, resolver.ProvenanceConfigPin:
		if _, exists := versions[decision.Version]; !exists {
			if decision.FromTarget {
				return "", "", "", fmt.Errorf("requested version %s for %s not found in declared versions", decision.Version, name)
			}
			return "", "", "", fmt.Errorf("config-pinned version %s for %s not found in declared versions", decision.Version, name)
		}
		pin = decision.Version
	case resolver.ProvenanceLock:
		if decision.Version != "" {
			pin = decision.Version
		} else if decision.Commit != "" {
			return "", decision.Commit, decision.Commit, nil
		}
	}

	if pin == "" && commitConstraint != "" {
		return "", commitConstraint, commitConstraint, nil
	}

	constraints := append([]string{}, semverConstraints...)
	if pin != "" {
		constraints = append(constraints, "="+pin)
	}
	version, err := api.BindPackageSelectVersionMulti(node.Pkg, constraints)
	if err != nil {
		return "", "", "", fmt.Errorf("select source version for %s: %w", name, err)
	}
	ref := api.BindPackageGetRef(node.Pkg, version)
	if ref == "" {
		return "", "", "", fmt.Errorf("source version %s for %s has no git ref", version, name)
	}
	expected := ""
	if decision.Commit != "" && decision.Version == version {
		expected = decision.Commit
	}
	return version, ref, expected, nil
}

func existingLocalSourceCommit(ctx *RuntimeContext, name string, node *resolver.PackageNode) (string, error) {
	if !node.HasOwnGit() {
		return "", nil
	}
	if node.Source != nil && node.Source.Link != nil && node.Source.Link.LocalSource {
		return node.Source.Link.Commit, nil
	}
	if store := ctx.sourceStore(); store != nil {
		if c := store.CommitFor(name); c != "" {
			return c, nil
		}
	}
	return "", nil
}

func (s *sourceStage) packageCommitKey(name, ownerCommit string) string {
	return sourceCommitKey(ownerCommit, s.sourceCommits[name])
}

func sourceCommitKey(ownerCommit, sourceCommit string) string {
	if sourceCommit != "" && sourceCommit != ownerCommit {
		if ownerCommit == "" {
			return sourceCommit
		}
		return ownerCommit + "\x00" + sourceCommit
	}
	return ownerCommit
}

// remoteTreeDir returns the SourceStore tree root for a remote owner key.
func remoteTreeDir(ctx *RuntimeContext, owner string) string {
	return ctx.sourceStore().TreeRoot(owner)
}

func rebaseSourcePath(path, oldRoot, newRoot, member string, otherRoots ...string) (string, error) {
	newRepo, err := sourceRepositoryRoot(newRoot, member)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(path) {
		if filepath.VolumeName(path) != "" {
			return "", fmt.Errorf("source path must be absolute or relative to its package: %s", path)
		}
		if _, err := sourceRepositoryRoot(oldRoot, member); err != nil {
			return "", err
		}
		path = filepath.Join(oldRoot, path)
	}
	for _, root := range append([]string{oldRoot}, otherRoots...) {
		oldRepo, err := sourceRepositoryRoot(root, member)
		if err != nil {
			return "", err
		}
		roots := []string{oldRepo}
		if resolved, err := filepath.EvalSymlinks(oldRepo); err == nil {
			if resolved != oldRepo {
				roots = append(roots, resolved)
			}
		} else if !os.IsNotExist(err) {
			return "", fmt.Errorf("resolve source repository %s: %w", oldRepo, err)
		}
		for _, candidate := range roots {
			if !strings.EqualFold(filepath.VolumeName(candidate), filepath.VolumeName(path)) {
				continue
			}
			rel, err := filepath.Rel(candidate, path)
			if err != nil {
				return "", fmt.Errorf("rebase source path %s from %s: %w", path, candidate, err)
			}
			if filepath.IsLocal(rel) {
				return filepath.Join(newRepo, rel), nil
			}
		}
	}
	return path, nil
}

func sourceRepositoryRoot(sourceDir, member string) (string, error) {
	if !filepath.IsAbs(sourceDir) {
		return "", fmt.Errorf("package source directory must be absolute: %s", sourceDir)
	}
	member = filepath.Clean(member)
	if !filepath.IsLocal(member) {
		return "", fmt.Errorf("source member must stay inside its repository: %s", member)
	}
	root := filepath.Clean(sourceDir)
	if member != "." {
		for range strings.Split(member, string(filepath.Separator)) {
			root = filepath.Dir(root)
		}
	}
	if filepath.Join(root, member) != filepath.Clean(sourceDir) {
		return "", fmt.Errorf("package source directory %s does not match repository member %s", sourceDir, member)
	}
	return root, nil
}
