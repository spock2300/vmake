package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	iexec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/internal/gitcmd"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/repo"
	"github.com/spock2300/vmake/pkg/resolver"
)

// ValidateSourceLink canonicalizes and validates one local source link.
// Links may target a native container (<repo>/<module>), a registry package
// (<repo>/<pkg>), a native SetGit member (<repo>/<module>/<path>), or a local
// SetGit package (// or //<path>).
func ValidateSourceLink(ctx context.Context, projectDir, depsDir, reposDir, name, path string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := api.ValidatePackageRef(name); err != nil {
		return "", fmt.Errorf("invalid link target %q: %w", name, err)
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(projectDir, path)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("linked source %s: %w", abs, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("linked source %s is not a directory", abs)
	}
	for _, root := range []string{depsDir, projectDir, reposDir} {
		if root == "" {
			continue
		}
		if fs.WithinDir(root, abs) {
			return "", fmt.Errorf("linked source %s must be outside %s", abs, root)
		}
	}
	if _, err := repo.GetCurrentCommitContext(ctx, abs); err != nil {
		return "", fmt.Errorf("linked source %s must be a git work tree: %w", abs, err)
	}
	workTree, err := iexec.RunWithOptions("git", gitcmd.Args("rev-parse", "--is-inside-work-tree"),
		iexec.RunOptions{Dir: abs, Context: ctx, Quiet: true, CaptureStderr: true})
	if err != nil || strings.TrimSpace(string(workTree)) != "true" {
		return "", fmt.Errorf("linked source %s must be a git work tree", abs)
	}
	if api.IsLocalPackageID(name) {
		return abs, nil
	}
	repoName, pkgName, ok := api.SplitPackageRef(name)
	if !ok || repoName == "" || pkgName == "" {
		return "", fmt.Errorf("invalid package reference %q", name)
	}
	mgr := repo.NewRepoManager(reposDir)
	if !mgr.Exists(repoName) {
		manifest, _, err := buildscript.LoadManifest(projectDir)
		if err != nil {
			return "", err
		}
		if manifest != nil {
			if _, ok := manifest.Repos[repoName]; ok {
				return abs, nil
			}
			if _, _, modSpec, ok := manifest.MatchModule(name); ok && modSpec.Path != "" {
				return abs, nil
			}
		}
		return "", fmt.Errorf("repository %q not found; run 'vmake repo list'", repoName)
	}
	if !mgr.IsNative(repoName) {
		if _, err := mgr.FindPackageGo(repoName, pkgName); err != nil {
			return "", fmt.Errorf("registry package %s: %w", name, err)
		}
	}
	return abs, nil
}

// ValidateSourceLinks validates every machine-local link before resolution.
func ValidateSourceLinks(ctx *RuntimeContext) (map[string]string, error) {
	if len(ctx.SourceLinks) == 0 {
		return nil, nil
	}
	links := make(map[string]string, len(ctx.SourceLinks))
	for name, path := range ctx.SourceLinks {
		abs, err := ValidateSourceLink(ctx.Context, ctx.Paths.ProjectDir, ctx.Paths.DepsDir, ctx.Paths.ReposDir, name, path)
		if err != nil {
			if ctx.LockPolicy.ReadOnly && errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("%w: %w", resolver.ErrSourceRequired, err)
			}
			return nil, err
		}
		links[name] = abs
	}
	return links, nil
}
