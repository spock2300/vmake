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
		"GIT_CONFIG", "GIT_PREFIX", "GIT_QUARANTINE_PATH", "GIT_IMPLICIT_WORK_TREE",
	}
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
	out, err := run(root, []string{"rev-parse", "--show-toplevel"}, exec.RunOptions{
		Context: ctx, Dir: target, Quiet: true, Env: map[string]string{"LC_ALL": "C"},
	})
	if err != nil {
		if e, ok := errors.AsType[*exec.CommandError](err); ok && strings.HasPrefix(e.Output, "fatal: not a git repository (or any") {
			return "", false, nil
		}
		return "", false, fmt.Errorf("identify Git worktree for %s in project root %s: %w", target, root, err)
	}
	top, err := fs.CanonicalPath(strings.TrimRight(string(out), "\r\n"))
	if err != nil {
		return "", false, err
	}
	if !fs.WithinDir(root, top) || !fs.WithinDir(top, target) {
		return "", false, nil
	}
	return top, true, nil
}

func GitProjectCommit(ctx context.Context, dir, projectRoot string) (string, bool, error) {
	root, ok, err := GitProjectTopLevel(ctx, dir, projectRoot)
	if err != nil || !ok {
		return "", false, err
	}
	return Head(ctx, root)
}

func Head(ctx context.Context, root string) (string, bool, error) {
	out, err := Run([]string{"rev-parse", "--verify", "--quiet", "HEAD^{commit}"}, exec.RunOptions{Context: ctx, Dir: root, Quiet: true})
	if code, ok := exec.ExitCode(err); ok && code == 1 {
		return "", false, nil
	}
	return exec.TrimOutput(out), err == nil, err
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
