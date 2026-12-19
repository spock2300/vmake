package repo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	exec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/internal/gitboundary"
	"github.com/spock2300/vmake/internal/urlredact"
	vlog "github.com/spock2300/vmake/pkg/log"
)

// runGit invokes git with the configuration vmake requires for reproducible
// checkouts; see internal/gitcmd.
func runGitCmd(args []string, opts exec.RunOptions) ([]byte, error) {
	out, err := gitboundary.Run(args, opts)
	if err != nil {
		return out, urlredact.RedactError(err, args...)
	}
	return out, nil
}

// gitNetworkTimeout is the timeout for network git operations (clone, fetch,
// submodule init, ls-remote). VMAKE_GIT_TIMEOUT (seconds) overrides it. The
// default is generous
// because slow upstreams (e.g. GitHub from mainland China) can take a long
// time; successful commands finish early, and progress is streamed meanwhile.
func gitNetworkTimeout() time.Duration {
	if s := os.Getenv("VMAKE_GIT_TIMEOUT"); s != "" {
		if secs, err := strconv.Atoi(s); err == nil && secs > 0 {
			return time.Duration(secs) * time.Second
		}
	}
	return 30 * time.Minute
}

func networkGitOptions(ctx context.Context, dir string) exec.RunOptions {
	env := map[string]string{"GIT_TERMINAL_PROMPT": "0"}
	opts := exec.RunOptions{
		Context: ctx,
		Dir:     dir,
		Timeout: gitNetworkTimeout(),
		Quiet:   vlog.IsQuiet(),
		Env:     env,
	}
	if !opts.Quiet {
		// Show git's own progress lines without the built-in delay.
		env["GIT_PROGRESS_DELAY"] = "0"
	}
	return opts
}

// progressArgs appends git's forced progress flag unless output is quiet.
func progressArgs(args []string) []string {
	if vlog.IsQuiet() {
		return args
	}
	return append(args, "--progress")
}

// networkGitError adds a timeout hint for slow upstreams.
func networkGitError(action string, err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s: timed out after %s (set VMAKE_GIT_TIMEOUT seconds to raise the limit): %w", action, gitNetworkTimeout(), err)
	}
	return fmt.Errorf("%s: %w", action, err)
}

func gitRunContext(ctx context.Context, dir string, args []string, timeout time.Duration) error {
	_, err := runGitCmd(args, exec.RunOptions{Context: ctx, Dir: dir, Timeout: timeout, Quiet: true})
	if err != nil {
		return fmt.Errorf("git %s in %s: %w", args[0], dir, err)
	}
	return nil
}

func Clone(url, dir string) error {
	return CloneContext(context.Background(), url, dir)
}

func CloneContext(ctx context.Context, url, dir string) error {
	return cloneRepo(ctx, url, dir, nil)
}

func cloneRepo(ctx context.Context, url, dir string, flags []string) error {
	args := progressArgs(append([]string{"clone"}, flags...))
	args = append(args, url, dir)
	_, err := runGitCmd(args, networkGitOptions(ctx, ""))
	if err != nil {
		fs.RemoveIfExists(dir)
		return networkGitError(fmt.Sprintf("git clone %s -> %s", RedactURL(url), dir), err)
	}
	return nil
}

// CloneShallowContext clones the default branch of url with a one-commit
// history, leaving the working tree unchecked-out so the caller can detach at
// the exact commit it needs.
func CloneShallowContext(ctx context.Context, url, dir string) error {
	return cloneRepo(ctx, url, dir, []string{"--no-checkout", "--depth", "1"})
}

// FetchShallowCommitContext initializes dir as a repository tracking url and
// fetches exactly commit at depth 1. Used when only a commit id is known, for
// example manifest checkouts. Servers without allowReachableSHA1InWant cannot
// serve arbitrary commits; callers fall back to a full clone.
func FetchShallowCommitContext(ctx context.Context, url, dir, commit string) error {
	if err := initRepoContext(ctx, url, dir); err != nil {
		return err
	}
	return fetchShallowFromContext(ctx, dir, "origin", commit)
}

func branchTrackingRef(localRef string) string {
	if rest, ok := strings.CutPrefix(localRef, "refs/heads/"); ok {
		return "refs/remotes/origin/" + rest
	}
	return localRef
}

// FetchShallowRefContext initializes dir as a repository tracking url and
// fetches localRef (e.g. refs/tags/v1) at depth 1, or the commit id when no
// ref name is known. It returns the local revision to check out.
func FetchShallowRefContext(ctx context.Context, url, dir, localRef, commit string) (string, error) {
	if err := initRepoContext(ctx, url, dir); err != nil {
		return "", err
	}
	if localRef != "" {
		target := branchTrackingRef(localRef)
		if err := fetchShallowFromContext(ctx, dir, "origin", "+"+localRef+":"+target); err != nil {
			return "", err
		}
		return target, nil
	}
	if commit == "" {
		return "", fmt.Errorf("cannot fetch %s from %s", localRef, RedactURL(url))
	}
	if err := fetchShallowFromContext(ctx, dir, "origin", commit); err != nil {
		return "", err
	}
	return commit, nil
}

func initRepoContext(ctx context.Context, url, dir string) error {
	if err := fs.EnsureDir(dir); err != nil {
		return err
	}
	if err := gitRunContext(ctx, dir, []string{"init"}, 0); err != nil {
		return err
	}
	return gitRunContext(ctx, dir, []string{"remote", "add", "origin", url}, 0)
}

// fetchShallowFromContext fetches specs from source at depth 1 into dir. A
// file:// source still runs upload-pack, so --depth 1 is honored and the
// result is marked shallow exactly as for a network remote.
func fetchShallowFromContext(ctx context.Context, dir, source string, specs ...string) error {
	return fetchShallow(ctx, dir, source, fmt.Sprintf("git fetch %s from %s in %s", strings.Join(specs, " "), RedactURL(source), dir), specs...)
}

func fetchShallow(ctx context.Context, dir, source, errLabel string, specs ...string) error {
	args := progressArgs(append([]string{"fetch", "--depth", "1", source}, specs...))
	_, err := runGitCmd(args, networkGitOptions(ctx, dir))
	if err != nil {
		return networkGitError(errLabel, err)
	}
	return nil
}

func revParseCommitContext(ctx context.Context, dir, rev string) (string, error) {
	output, err := runGitCmd([]string{"rev-parse", "--verify", "--end-of-options", rev + "^{commit}"}, exec.RunOptions{
		Context: ctx, Dir: dir, Quiet: true,
	})
	if err != nil {
		return "", fmt.Errorf("resolve %s in %s: %w", rev, dir, err)
	}
	return exec.TrimOutput(output), nil
}

// ListRemoteTags lists upstream tag names; see ListRemoteTagsContext.
func ListRemoteTags(urls []string) ([]string, error) {
	return ListRemoteTagsContext(context.Background(), urls)
}

func tryURLs[T any](ctx context.Context, urls []string, fn func(url string) (T, error)) (T, error) {
	var zero, last T
	var lastErr error
	for _, url := range urls {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		v, err := fn(url)
		if err == nil {
			return v, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no git URL configured")
	}
	return last, lastErr
}

// ListRemoteTagsContext lists upstream tag names, trying each URL in order.
// This is how versions are discovered without downloading any objects.
func ListRemoteTagsContext(ctx context.Context, urls []string) ([]string, error) {
	return tryURLs(ctx, urls, func(url string) ([]string, error) {
		opts := networkGitOptions(ctx, "")
		opts.Quiet = true
		output, err := runGitCmd([]string{"ls-remote", "--tags", "--refs", url}, opts)
		if err != nil {
			return nil, networkGitError(fmt.Sprintf("ls-remote --tags %s", RedactURL(url)), err)
		}
		var tags []string
		for line := range strings.SplitSeq(exec.TrimOutput(output), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 {
				if tag, ok := strings.CutPrefix(fields[1], "refs/tags/"); ok {
					tags = append(tags, tag)
				}
			}
		}
		return tags, nil
	})
}

// ResolveRemoteHeadContext resolves the default-branch tip of the first
// reachable URL via `git ls-remote --symref`.
func ResolveRemoteHeadContext(ctx context.Context, urls []string) (string, error) {
	return tryURLs(ctx, urls, func(url string) (string, error) {
		opts := networkGitOptions(ctx, "")
		opts.Quiet = true
		output, err := runGitCmd([]string{"ls-remote", "--symref", url, "HEAD"}, opts)
		if err != nil {
			return "", networkGitError(fmt.Sprintf("ls-remote %s HEAD", RedactURL(url)), err)
		}
		for line := range strings.SplitSeq(exec.TrimOutput(output), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 && fields[1] == "HEAD" {
				return fields[0], nil
			}
		}
		return "", fmt.Errorf("remote HEAD not found on %s", RedactURL(url))
	})
}

// ResolveRemoteRefContext resolves a tag, branch or commit id on the first
// reachable URL to a commit id. It also returns the local ref name to fetch
// (empty for plain commit ids), so callers can materialize the exact
// namespace without probing. With an empty ref the remote HEAD is used.
func ResolveRemoteRefContext(ctx context.Context, urls []string, ref string) (string, string, error) {
	if ref == "" {
		commit, err := ResolveRemoteHeadContext(ctx, urls)
		return commit, "", err
	}
	type refPair struct{ commit, localRef string }
	res, err := tryURLs(ctx, urls, func(url string) (refPair, error) {
		c, r, err := resolveRemoteRefOne(ctx, url, ref)
		return refPair{c, r}, err
	})
	return res.commit, res.localRef, err
}

// resolveRemoteRefOne resolves ref on a single URL. Annotated tags prefer the
// peeled commit; tags win over branches of the same name. HEAD and fully
// qualified refs (refs/heads/x, refs/tags/x) resolve in their own namespace.
func resolveRemoteRefOne(ctx context.Context, url, ref string) (string, string, error) {
	opts := networkGitOptions(ctx, "")
	opts.Quiet = true
	var args []string
	switch {
	case ref == "HEAD":
		args = []string{"ls-remote", "--symref", url, "HEAD"}
	case strings.HasPrefix(ref, "refs/"):
		args = []string{"ls-remote", "--symref", url, ref + "^{}", ref}
	default:
		args = []string{"ls-remote", "--symref", url, "refs/tags/" + ref + "^{}", "refs/tags/" + ref, "refs/heads/" + ref}
	}
	output, err := runGitCmd(args, opts)
	if err != nil {
		return "", "", networkGitError(fmt.Sprintf("ls-remote %s (%s)", RedactURL(url), ref), err)
	}
	remote := make(map[string]string)
	for _, line := range strings.Split(exec.TrimOutput(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 {
			remote[fields[1]] = fields[0]
		}
	}
	switch {
	case ref == "HEAD":
		if commit := remote["HEAD"]; commit != "" {
			return commit, "", nil
		}
	case strings.HasPrefix(ref, "refs/"):
		if commit := remote[ref+"^{}"]; commit != "" {
			return commit, ref, nil
		}
		if commit := remote[ref]; commit != "" {
			return commit, ref, nil
		}
	default:
		if commit := remote["refs/tags/"+ref+"^{}"]; commit != "" {
			return commit, "refs/tags/" + ref, nil
		}
		if commit := remote["refs/tags/"+ref]; commit != "" {
			return commit, "refs/tags/" + ref, nil
		}
		if commit := remote["refs/heads/"+ref]; commit != "" {
			return commit, "refs/heads/" + ref, nil
		}
	}
	if validCommitID(ref) {
		return ref, "", nil
	}
	return "", "", fmt.Errorf("ref %s not found on %s", ref, RedactURL(url))
}

// CheckoutDetachContext checks out an arbitrary commit in a detached HEAD.
func CheckoutDetachContext(ctx context.Context, dir, commit string) error {
	return gitRunContext(ctx, dir, []string{"checkout", "--force", "--detach", commit}, 0)
}

func InitSubmodulesContext(ctx context.Context, dir string) error {
	return initSubmodules(ctx, dir, false)
}

func initSubmodules(ctx context.Context, dir string, offline bool) error {
	args := []string{"submodule", "update", "--init", "--depth", "1", "--recursive"}
	opts := networkGitOptions(ctx, dir)
	if offline {
		opts.Env["GIT_ALLOW_PROTOCOL"] = ""
		args = append(args, "--no-fetch")
	}
	_, err := runGitCmd(progressArgs(args), opts)
	if err != nil {
		if offline {
			return fmt.Errorf("offline mode: could not check out submodules in %s from local objects: %w", dir, err)
		}
		return networkGitError(fmt.Sprintf("git submodule update --init in %s", dir), err)
	}
	return nil
}

func FetchTagsContext(ctx context.Context, dir string) error {
	args := progressArgs([]string{"fetch", "--all", "--tags"})
	_, err := runGitCmd(args, networkGitOptions(ctx, dir))
	if err != nil {
		return networkGitError(fmt.Sprintf("git fetch --all --tags in %s", dir), err)
	}
	return nil
}

func Checkout(dir, ref string) error {
	return CheckoutContext(context.Background(), dir, ref)
}

func CheckoutContext(ctx context.Context, dir, ref string) error {
	return CheckoutProjectWorktree(ctx, dir, ref, dir)
}

func CheckoutProjectWorktree(ctx context.Context, target, ref, projectRoot string) error {
	root, ok, err := gitboundary.GitProjectTopLevel(ctx, target, projectRoot)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("refusing checkout in an enclosing repository: regenerate the manifest with 'vmake build -i' or initialize Git at the project root %s; no project worktree contains %s", projectRoot, target)
	}
	if strings.HasPrefix(ref, "-") {
		return fmt.Errorf("invalid checkout ref %q", ref)
	}
	if _, err := revParseCommitContext(ctx, root, ref); err != nil {
		return err
	}
	return gitRunContext(ctx, root, []string{"checkout", "--force", ref, "--"}, 0)
}

func FetchAndReset(dir string) error {
	return FetchAndResetContext(context.Background(), dir)
}

func FetchAndResetContext(ctx context.Context, dir string) error {
	if err := FetchTagsContext(ctx, dir); err != nil {
		return err
	}
	return gitRunContext(ctx, dir, []string{"reset", "--hard", "origin/HEAD"}, 0)
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func GetCurrentCommit(dir string) (string, error) {
	return GetCurrentCommitContext(context.Background(), dir)
}

func GetCurrentCommitContext(ctx context.Context, dir string) (string, error) {
	root, err := gitboundary.RequireRoot(ctx, dir)
	if err != nil {
		return "", err
	}
	return revParseCommitContext(ctx, root, "HEAD")
}

func ResolveRemoteCommitContext(ctx context.Context, url, ref string) (string, error) {
	args := []string{"ls-remote", url, "refs/tags/" + ref + "^{}", "refs/tags/" + ref, ref}
	opts := networkGitOptions(ctx, "")
	opts.Quiet = true
	output, err := runGitCmd(args, opts)
	if err != nil {
		return "", networkGitError(fmt.Sprintf("ls-remote %s (%s)", RedactURL(url), ref), err)
	}
	commit := ""
	for _, line := range strings.Split(exec.TrimOutput(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		if strings.HasSuffix(fields[1], "^{}") {
			return fields[0], nil
		}
		if commit == "" {
			commit = fields[0]
		}
	}
	if commit == "" && validCommitID(ref) {
		return ref, nil
	}
	if commit == "" {
		return "", fmt.Errorf("ref %s not found on %s", ref, RedactURL(url))
	}
	return commit, nil
}

func validCommitID(commit string) bool {
	return (len(commit) == 40 || len(commit) == 64) && strings.Trim(commit, "0123456789abcdef") == ""
}

func IsCommitID(commit string) bool {
	return validCommitID(commit)
}

func IsDirtyContext(ctx context.Context, dir string) bool {
	output, err := runGitCmd([]string{"status", "--porcelain"}, exec.RunOptions{Context: ctx, Dir: dir, Quiet: true})
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(output)) != ""
}

func DescribeTagContext(ctx context.Context, dir string) (string, error) {
	root, err := gitboundary.RequireRoot(ctx, dir)
	if err != nil {
		return "", err
	}
	output, err := runGitCmd([]string{"describe", "--tags", "--exact-match", "HEAD"}, exec.RunOptions{Context: ctx, Dir: root, Quiet: true})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", err
		}
		return "", nil
	}
	return exec.TrimOutput(output), nil
}

func GitRevParse(dir string) string {
	commit, _ := GetCurrentCommit(dir)
	if commit == "" {
		return "unknown"
	}
	return commit
}

func IsPatchAppliedContext(ctx context.Context, dir, patchFile string) (bool, error) {
	_, err := runGitCmd([]string{"apply", "--reverse", "--check", patchFile}, exec.RunOptions{Context: ctx, Dir: dir, Quiet: true})
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false, err
	}
	return err == nil, nil
}

func ApplyPatchContext(ctx context.Context, dir, patchFile string) error {
	if err := gitRunContext(ctx, dir, []string{"update-index", "-q", "--refresh"}, 0); err != nil {
		return err
	}
	return gitRunContext(ctx, dir, []string{"apply", "--3way", patchFile}, 0)
}
