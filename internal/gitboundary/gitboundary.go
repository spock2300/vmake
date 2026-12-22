package gitboundary

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/internal/gitcmd"
)

func LocatorEnv() []string {
	return []string{
		"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
		"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE", "GIT_SHALLOW_FILE", "GIT_GRAFT_FILE",
		"GIT_CONFIG", "GIT_CONFIG_COUNT", "GIT_CONFIG_PARAMETERS", "GIT_PREFIX", "GIT_QUARANTINE_PATH",
		"GIT_IMPLICIT_WORK_TREE",
	}
}

// LocatorEnvPrefixes lists environment-variable prefixes removed from every
// git child process so injected config entries cannot leak into vmake calls.
func LocatorEnvPrefixes() []string {
	return []string{"GIT_CONFIG_KEY_", "GIT_CONFIG_VALUE_"}
}

func Ceiling(root string) string {
	parent := filepath.Dir(root)
	if inherited := os.Getenv("GIT_CEILING_DIRECTORIES"); inherited != "" {
		return parent + string(filepath.ListSeparator) + inherited
	}
	return parent
}

func Run(args []string, opts exec.RunOptions) ([]byte, error) {
	root := ""
	if opts.Dir != "" {
		var err error
		root, err = fs.CanonicalPath(opts.Dir)
		if err != nil {
			return nil, err
		}
		opts.Dir = root
	}
	return run(root, args, opts)
}

func run(root string, args []string, opts exec.RunOptions) ([]byte, error) {
	opts.UnsetEnv = append(LocatorEnv(), opts.UnsetEnv...)
	opts.UnsetEnvPrefixes = append(LocatorEnvPrefixes(), opts.UnsetEnvPrefixes...)
	if root != "" {
		if strings.ContainsRune(filepath.Dir(root), filepath.ListSeparator) {
			return nil, fmt.Errorf("cannot set Git discovery ceiling for %q: parent contains %q", root, filepath.ListSeparator)
		}
		env := map[string]string{}
		maps.Copy(env, opts.Env)
		env["GIT_CEILING_DIRECTORIES"] = Ceiling(root)
		opts.Env = env
	}
	return exec.RunWithOptions("git", gitcmd.Args(args...), opts)
}

func GitProjectTopLevel(ctx context.Context, dir, projectRoot string) (string, bool, error) {
	if dir == "" || projectRoot == "" {
		return "", false, errors.New("Git discovery requires an explicit directory and project root")
	}
	root, err := fs.CanonicalPath(projectRoot)
	if err != nil {
		return "", false, err
	}
	target, err := fs.CanonicalPath(dir)
	if err != nil {
		return "", false, err
	}
	if !fs.WithinDir(root, target) {
		return "", false, nil
	}
	marker := target
	for {
		_, err := os.Lstat(filepath.Join(marker, ".git"))
		if err == nil {
			break
		}
		if !os.IsNotExist(err) {
			return "", false, err
		}
		parent := filepath.Dir(marker)
		if parent == marker || !fs.WithinDir(root, parent) {
			return "", false, nil
		}
		marker = parent
	}
	out, err := run(root, []string{"rev-parse", "--show-toplevel", "--absolute-git-dir"}, exec.RunOptions{
		Context: ctx, Dir: target, Quiet: true, Env: map[string]string{"LC_ALL": "C"},
	})
	if err != nil {
		return "", false, wrapGitQueryError(target, "identify Git worktree in project root "+root, err)
	}
	paths := strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n"), "\n")
	if len(paths) != 2 || !filepath.IsAbs(paths[0]) || !filepath.IsAbs(paths[1]) {
		return "", false, fmt.Errorf("invalid Git worktree paths for %q", target)
	}
	top, err := fs.CanonicalPath(paths[0])
	if err != nil {
		return "", false, err
	}
	if !fs.WithinDir(root, top) || !fs.WithinDir(top, target) || top != marker {
		return "", false, nil
	}
	gitDir, err := fs.CanonicalPath(paths[1])
	if err != nil {
		return "", false, err
	}
	if err := validateWorktreeMarker(ctx, root, top, gitDir); err != nil {
		return "", false, err
	}
	return top, true, nil
}

func validateWorktreeMarker(ctx context.Context, projectRoot, top, gitDir string) error {
	if fs.WithinDir(top, gitDir) {
		return nil
	}
	refusal := fmt.Errorf("refusing Git metadata %s outside project worktree %s (project root %s): use an independent checkout or repair the worktree registration", gitDir, top, projectRoot)
	want := filepath.Join(top, ".git")
	backlink, err := os.ReadFile(filepath.Join(gitDir, "gitdir"))
	if os.IsNotExist(err) {
		want = top
		backlink, err = run(projectRoot, []string{"config", "--local", "--get", "core.worktree"}, exec.RunOptions{Context: ctx, Dir: top, Quiet: true})
		if code, ok := exec.ExitCode(err); ok && code == 1 {
			return refusal
		}
	}
	if err != nil {
		return err
	}
	path := strings.TrimRight(string(backlink), "\r\n")
	if !filepath.IsAbs(path) {
		path = filepath.Join(gitDir, path)
	}
	actual, err := fs.CanonicalPath(path)
	if err != nil || actual != want {
		return refusal
	}
	return nil
}

func GitProjectCommit(ctx context.Context, dir, projectRoot string) (string, bool, error) {
	root, ok, err := GitProjectTopLevel(ctx, dir, projectRoot)
	if err != nil || !ok {
		return "", false, err
	}
	return Head(ctx, root)
}

// GitLocalPathModuleCommit resolves the commit of a vmake.json path module.
// Targets inside the project root keep project-scoped discovery. An explicit
// external module directory contributes a commit only when the directory
// itself is a Git worktree root with a valid HEAD; ancestors are never searched.
func GitLocalPathModuleCommit(ctx context.Context, dir, projectRoot string) (string, bool, error) {
	if dir == "" || projectRoot == "" {
		return "", false, errors.New("Git discovery requires an explicit directory and project root")
	}
	root, err := fs.CanonicalPath(projectRoot)
	if err != nil {
		return "", false, err
	}
	target, err := fs.CanonicalPath(dir)
	if err != nil {
		return "", false, err
	}
	if fs.WithinDir(root, target) {
		return GitProjectCommit(ctx, target, root)
	}
	if _, err := os.Lstat(filepath.Join(target, ".git")); err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, err
	}
	out, err := run(target, []string{"rev-parse", "--show-toplevel", "--absolute-git-dir"}, exec.RunOptions{
		Context: ctx, Dir: target, Quiet: true, Env: map[string]string{"LC_ALL": "C"},
	})
	if err != nil {
		return "", false, wrapGitQueryError(target, "identify Git worktree", err)
	}
	paths := strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n"), "\n")
	if len(paths) != 2 || !filepath.IsAbs(paths[0]) || !filepath.IsAbs(paths[1]) {
		return "", false, fmt.Errorf("invalid Git worktree paths for %q", target)
	}
	top, err := fs.CanonicalPath(paths[0])
	if err != nil {
		return "", false, err
	}
	if top != target {
		return "", false, nil
	}
	gitDir, err := fs.CanonicalPath(paths[1])
	if err != nil {
		return "", false, err
	}
	if err := validateWorktreeMarker(ctx, root, top, gitDir); err != nil {
		return "", false, err
	}
	commit, ok, err := Head(ctx, top)
	if err != nil {
		return "", false, err
	}
	return commit, ok, nil
}

const maxGitErrorOutput = 512

func boundedGitOutput(output string) string {
	summary := strings.Join(strings.Fields(output), " ")
	if len(summary) > maxGitErrorOutput {
		summary = summary[:maxGitErrorOutput] + "..."
	}
	return summary
}

func wrapGitQueryError(target, action string, err error) error {
	if err == nil {
		return nil
	}
	if code, ok := exec.ExitCode(err); ok {
		var summary string
		if cmdErr, isCmd := errors.AsType[*exec.CommandError](err); isCmd {
			summary = boundedGitOutput(cmdErr.Output)
		}
		if summary != "" {
			return fmt.Errorf("%s for %s (exit %d): %s", action, target, code, summary)
		}
		return fmt.Errorf("%s for %s (exit %d): %w", action, target, code, err)
	}
	return fmt.Errorf("%s for %s: %w", action, target, err)
}

func Head(ctx context.Context, root string) (string, bool, error) {
	out, err := Run([]string{"rev-parse", "--verify", "--quiet", "HEAD^{commit}"}, exec.RunOptions{
		Context: ctx, Dir: root, Quiet: true, Env: map[string]string{"LC_ALL": "C"},
	})
	if code, ok := exec.ExitCode(err); ok && code == 1 {
		return "", false, nil
	}
	if err != nil {
		return "", false, wrapGitQueryError(root, "resolve HEAD", err)
	}
	return exec.TrimOutput(out), true, nil
}

func Origin(dir string) (string, error) {
	root, err := RequireRoot(context.Background(), dir)
	if err != nil {
		return "", err
	}
	output, err := Run([]string{"config", "--local", "--get", "remote.origin.url"}, exec.RunOptions{Dir: root, Quiet: true})
	if code, ok := exec.ExitCode(err); ok && code == 1 {
		return "", nil
	}
	return exec.TrimOutput(output), err
}

func RequireRoot(ctx context.Context, dir string) (string, error) {
	top, ok, err := GitProjectTopLevel(ctx, dir, dir)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("%s must be an independent Git worktree root, not a subdirectory of an enclosing repository", dir)
	}
	return top, nil
}
