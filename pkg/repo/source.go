package repo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/internal/flock"
	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/internal/jsonio"
	"github.com/spock2300/vmake/internal/storage"
	"github.com/spock2300/vmake/pkg/api"
	vlog "github.com/spock2300/vmake/pkg/log"
)

// SourceManager materializes one shallow working tree per package under the
// project dependency directory. The requested commit/ref is fetched into a
// shared content-addressed object cache once, then the working tree is built
// from that cache with a depth-1 local fetch, so the tree stays shallow,
// single-commit and self-contained while reusing objects across projects. The
// tree survives across build configurations and is re-created in place when the
// pinned commit or patch set changes.
//
//	<depDir>/src/<key>/src          working tree (one per package)
//	<depDir>/src/<key>/state.json   materialization identity
//	<depDir>/out/<key>/...          per-build outputs (remote packages)
//	<cacheDir>/git/<urlhash>.git       shared object cache (one per upstream URL)
//	<cacheDir>/_locks/tree_*.lock      per-tree materialization locks
//	<cacheDir>/_locks/cache_*.lock     per-cache-repo locks
type gitTransport struct {
	ResolveRemoteRef    func(ctx context.Context, urls []string, ref string) (commit, localRef string, err error)
	ResolveRemoteRefOne func(ctx context.Context, url, ref string) (commit, localRef string, err error)
	FetchShallowCommit  func(ctx context.Context, url, dir, commit string) error
	FetchShallowRef     func(ctx context.Context, url, dir, localRef, commit string) (string, error)
	CloneShallow        func(ctx context.Context, url, dir string) error
	CloneFull           func(ctx context.Context, url, dir string) error
	InitSubmodules      func(ctx context.Context, dir string, offline bool) error
}

func defaultGitTransport() gitTransport {
	return gitTransport{
		ResolveRemoteRef:    ResolveRemoteRefContext,
		ResolveRemoteRefOne: resolveRemoteRefOne,
		FetchShallowCommit:  FetchShallowCommitContext,
		FetchShallowRef:     FetchShallowRefContext,
		CloneShallow:        CloneShallowContext,
		CloneFull:           CloneContext,
		InitSubmodules:      initSubmodules,
	}
}

type SourceManager struct {
	ctx       context.Context
	depDir    string
	cacheRoot string
	locksDir  string
	session   *storage.Session
	cache     *ObjectCache
	transport *gitTransport
}

func NewSourceManager(depDir, cacheDir string) *SourceManager {
	t := defaultGitTransport()
	return &SourceManager{
		ctx:       context.Background(),
		depDir:    depDir,
		cacheRoot: cacheDir,
		locksDir:  filepath.Join(cacheDir, "_locks"),
		cache:     NewObjectCache(cacheDir),
		transport: &t,
	}
}

func (m *SourceManager) git() gitTransport {
	if m.transport != nil {
		return *m.transport
	}
	return defaultGitTransport()
}

func (m *SourceManager) WithContext(ctx context.Context) *SourceManager {
	if ctx == nil {
		ctx = context.Background()
	}
	m.ctx = ctx
	return m
}

func (m *SourceManager) context() context.Context {
	if m.ctx != nil {
		return m.ctx
	}
	return context.Background()
}

func (m *SourceManager) WithSession(session *storage.Session) *SourceManager {
	m.session = session
	return m
}

func (m *SourceManager) Session() *storage.Session {
	return m.session
}

func (m *SourceManager) acquireAccess(exclusive bool) (func(), error) {
	if err := m.context().Err(); err != nil {
		return nil, err
	}
	if m.session != nil {
		if err := m.session.CheckAccess(m.cacheRoot, exclusive); err != nil {
			return nil, err
		}
		return func() {}, nil
	}
	session, err := storage.AcquireContext(m.context(), "", m.cacheRoot, exclusive)
	if err != nil {
		return nil, err
	}
	return func() { _ = session.Close() }, nil
}

// TreeDir is the package tree root for key inside the dependency directory
// (unified layout: <depDir>/src/<canonical-key>).
func (m *SourceManager) TreeDir(key string) string {
	canon := CanonicalSourceKey(key)
	if canon == "" {
		return filepath.Join(m.depDir, "src", filepath.FromSlash(key))
	}
	return filepath.Join(m.depDir, "src", filepath.FromSlash(canon))
}

func (m *SourceManager) CacheDir() string {
	return m.cacheRoot
}

func (m *SourceManager) HasCachedCommit(urls []string, commit string) bool {
	if commit == "" || m.cache == nil || !m.cache.Enabled() {
		return false
	}
	for _, url := range urls {
		if m.cache.Has(url, commit) {
			return true
		}
	}
	return false
}

// treePath resolves a tree key under <depDir>/src/ and rejects keys that would
// escape the dependency directory.
func (m *SourceManager) treePath(key string) (string, error) {
	rawClean := filepath.Clean(filepath.FromSlash(key))
	if rawClean == "." || rawClean == "" || (!strings.HasPrefix(key, "//") && !filepath.IsLocal(rawClean)) {
		return "", fmt.Errorf("invalid package tree key %q", key)
	}
	canon := CanonicalSourceKey(key)
	if canon == "" {
		return "", fmt.Errorf("invalid package tree key %q", key)
	}
	clean := filepath.Clean(filepath.Join("src", filepath.FromSlash(canon)))
	if clean == "." || clean == "" || !filepath.IsLocal(clean) {
		return "", fmt.Errorf("invalid package tree key %q", key)
	}
	return filepath.Join(m.depDir, clean), nil
}

// TreeState records how a package tree was materialized.
type TreeState struct {
	URLs           []string `json:"urls"`
	Version        string   `json:"version,omitempty"`
	Ref            string   `json:"ref,omitempty"`
	Commit         string   `json:"commit"`
	PatchHash      string   `json:"patchHash,omitempty"`
	Submodules     bool     `json:"submodules,omitempty"`
	PatchesApplied bool     `json:"patchesApplied,omitempty"`
}

func (m *SourceManager) statePath(root string) string {
	return filepath.Join(root, "state.json")
}

func (m *SourceManager) ReadState(root string) (*TreeState, error) {
	var st TreeState
	if err := jsonio.Load(m.statePath(root), &st); err != nil {
		// A missing or corrupt state file means "no materialized identity":
		// the next EnsureSource re-materializes instead of blocking forever.
		return nil, nil
	}
	return &st, nil
}

// CommitAt reports the commit of a materialized tree rooted at root, or "".
func (m *SourceManager) CommitAt(root string) string {
	st, err := m.ReadState(root)
	if err != nil || st == nil {
		return ""
	}
	srcDir := filepath.Join(root, "src")
	if !fs.FileExists(filepath.Join(srcDir, ".git")) {
		return ""
	}
	if m.treeHead(srcDir) != st.Commit {
		return ""
	}
	return st.Commit
}

// treeHead reads the checked-out commit of a working tree, or "" when the
// repository is missing or corrupt.
func (m *SourceManager) treeHead(srcDir string) string {
	out, err := runGitCmd([]string{"rev-parse", "--verify", "HEAD^{commit}"}, exec.RunOptions{
		Context: m.context(), Dir: srcDir, Quiet: true,
	})
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// validateManagedPath refuses symlinks in the managed dependency path. VMake
// may reset or clean these trees; following a link could modify a user source
// checkout.
func (m *SourceManager) validateManagedPath(path string) error {
	return fs.ValidateManagedPath(m.depDir, path)
}

// SourceRequest describes one materialization request. Key identifies the
// package (locks, logging); Root overrides the default <depDir>/<key> tree
// location (used for native members carrying their own repository).
// ResolveOnly relaxes the identity check to the commit: resolution reads
// build.go before patches and submodules are known, so it must reuse a tree
// materialized by the build phase instead of re-creating it.
type SourceRequest struct {
	Key         string
	Root        string
	URLs        []string
	Version     string
	Ref         string
	Commit      string
	PatchHash   string
	Submodules  bool
	Refresh     bool
	ResolveOnly bool
	Offline     bool
}

type SourceResult struct {
	Root         string
	SrcDir       string
	URL          string
	Commit       string
	Materialized bool
}

func (m *SourceManager) result(root, srcDir, url, commit string, materialized bool) *SourceResult {
	return &SourceResult{Root: root, SrcDir: srcDir, URL: url, Commit: commit, Materialized: materialized}
}

// reusableState reports whether the on-disk tree matches the request identity
// closely enough for EnsureSource to reuse it without materializing. It is the
// single reuse rule shared by EnsureSource and WouldMaterialize.
func (m *SourceManager) reusableState(req SourceRequest, state *TreeState, srcDir string) bool {
	if state == nil || (len(req.URLs) > 0 && !sameURLs(state.URLs, req.URLs)) {
		return false
	}
	if !fs.FileExists(filepath.Join(srcDir, ".git")) {
		return false
	}
	if m.treeHead(srcDir) != state.Commit {
		return false
	}
	if state.PatchHash != "" && !state.PatchesApplied {
		return false
	}
	if req.ResolveOnly {
		return true
	}
	if state.PatchHash != req.PatchHash || state.Submodules != req.Submodules {
		return false
	}
	if req.Submodules && !m.submodulesReady(srcDir) {
		return false
	}
	return true
}

func (m *SourceManager) submodulesReady(srcDir string) bool {
	if !fs.FileExists(filepath.Join(srcDir, ".gitmodules")) {
		return true
	}
	out, err := runGitCmd([]string{"submodule", "status", "--recursive"}, exec.RunOptions{
		Context: m.context(), Dir: srcDir, Quiet: true,
	})
	if err != nil {
		return false
	}
	raw := strings.TrimRight(string(out), "\r\n")
	if raw == "" {
		return true
	}
	for _, line := range strings.Split(raw, "\n") {
		if len(line) == 0 || line[0] != ' ' {
			return false
		}
	}
	return true
}

// WouldMaterialize reports whether EnsureSource would fetch or recreate the
// tree for req. A false result means EnsureSource is expected to return an
// existing reusable tree without touching the network.
func (m *SourceManager) WouldMaterialize(req SourceRequest) bool {
	root := req.Root
	if root == "" {
		var err error
		root, err = m.treePath(req.Key)
		if err != nil {
			return true
		}
	}
	srcDir := filepath.Join(root, "src")
	if m.validateManagedPath(srcDir) != nil {
		return true
	}
	state, err := m.ReadState(root)
	if err != nil || !m.reusableState(req, state, srcDir) {
		return true
	}
	if req.Commit != "" {
		return state.Commit != req.Commit
	}
	if req.Refresh {
		return true
	}
	if req.Ref != "" {
		return !(state.Ref == req.Ref && state.Version == req.Version)
	}
	return false
}

// EnsureSource materializes the package tree at the requested commit (or ref)
// and returns its paths. A tree already materialized with the same commit,
// patch set and submodule setting is reused without touching the network.
func (m *SourceManager) EnsureSource(req SourceRequest) (*SourceResult, error) {
	root := req.Root
	if root == "" {
		var err error
		root, err = m.treePath(req.Key)
		if err != nil {
			return nil, err
		}
	}
	srcDir := filepath.Join(root, "src")
	if err := m.validateManagedPath(root); err != nil {
		return nil, err
	}
	if err := m.validateManagedPath(srcDir); err != nil {
		return nil, err
	}

	release, err := m.acquireAccess(false)
	if err != nil {
		return nil, err
	}
	defer release()
	lockName := "tree_" + storage.OwnerKey(req.Key)[:16] + ".lock"
	lock, err := flock.AcquireContext(m.context(), filepath.Join(m.locksDir, lockName))
	if err != nil {
		return nil, fmt.Errorf("acquire tree lock for %s: %w", req.Key, err)
	}
	defer lock.Release()

	state, err := m.ReadState(root)
	if err != nil {
		return nil, err
	}
	if m.reusableState(req, state, srcDir) {
		if req.Commit != "" && state.Commit == req.Commit {
			return m.result(root, srcDir, firstURL(state.URLs, req.URLs), state.Commit, false), nil
		}
		if req.Commit == "" && req.Ref != "" && state.Ref == req.Ref && state.Version == req.Version && !req.Refresh {
			return m.result(root, srcDir, firstURL(state.URLs, req.URLs), state.Commit, false), nil
		}
		if req.Commit == "" && req.Ref == "" && !req.Refresh {
			return m.result(root, srcDir, firstURL(state.URLs, req.URLs), state.Commit, false), nil
		}
	}
	if len(req.URLs) == 0 {
		return nil, fmt.Errorf("package %s has no git URL and no reusable tree", req.Key)
	}

	commit, localRef, err := m.resolveTargetRevision(req, state, srcDir)
	if err != nil {
		return nil, err
	}

	if m.reusableState(req, state, srcDir) && state.Commit == commit {
		return m.result(root, srcDir, firstURL(state.URLs, req.URLs), commit, false), nil
	}

	url, actual, err := m.materialize(req, root, srcDir, state, commit, localRef)
	if err != nil {
		return nil, err
	}
	commit = actual

	state = &TreeState{
		URLs:       append([]string{}, req.URLs...),
		Version:    req.Version,
		Ref:        req.Ref,
		Commit:     commit,
		PatchHash:  req.PatchHash,
		Submodules: req.Submodules,
	}
	if req.ResolveOnly {
		// Resolution materializes a clean tree; the build phase re-applies
		// patches and records the applied hash afterwards.
		state.PatchHash = ""
	}
	if err := jsonio.Save(m.statePath(root), state); err != nil {
		return nil, fmt.Errorf("record tree state for %s: %w", req.Key, err)
	}
	return m.result(root, srcDir, url, commit, true), nil
}

func (m *SourceManager) resolveTargetRevision(req SourceRequest, state *TreeState, srcDir string) (string, string, error) {
	if req.Commit != "" {
		return req.Commit, "", nil
	}
	if validCommitID(req.Ref) {
		return req.Ref, "", nil
	}
	if req.Offline {
		if cached, cachedRef, ok := cachedRefCommit(m.cache, req.URLs, req.Ref); ok {
			return cached, cachedRef, nil
		}
		if state != nil && state.Commit != "" && m.treeHead(srcDir) == state.Commit && offlineRefMatch(state, req) {
			return state.Commit, "", nil
		}
		return "", "", fmt.Errorf("offline mode: cannot resolve %s for %s without network", req.Ref, req.Key)
	}

	refLabel := req.Ref
	if refLabel == "" {
		refLabel = "HEAD"
	}
	vlog.Info("  %s: resolving %s from %s", req.Key, refLabel, strings.Join(req.URLs, ", "))
	resolved, refName, err := m.git().ResolveRemoteRef(m.context(), req.URLs, req.Ref)
	if err == nil {
		return resolved, refName, nil
	}
	if cached, cachedRef, ok := cachedRefCommit(m.cache, req.URLs, req.Ref); ok {
		vlog.Info("  %s: cannot reach %s (%v); using cached %s at %s", req.Key, strings.Join(req.URLs, ", "), err, req.Ref, ShortCommit(cached))
		return cached, cachedRef, nil
	}
	if state != nil && state.Commit != "" && m.treeHead(srcDir) == state.Commit && offlineRefMatch(state, req) {
		vlog.Info("  %s: cannot reach %s (%v); keeping existing tree at %s", req.Key, strings.Join(req.URLs, ", "), err, ShortCommit(state.Commit))
		return state.Commit, "", nil
	}
	return "", "", fmt.Errorf("resolve source for %s: %w", req.Key, err)
}

func firstURL(stateURLs, fallback []string) string {
	if len(stateURLs) > 0 {
		return stateURLs[0]
	}
	if len(fallback) > 0 {
		return fallback[0]
	}
	return ""
}

// sameURLs reports whether two ordered URL lists name the same origins. The
// URL list is part of a tree's identity: reusing a checkout after the
// declared upstream changed would silently build the wrong source.
func sameURLs(a, b []string) bool {
	return slices.Equal(a, b)
}

// cachedRefCommit looks up the commit the object cache recorded for ref on any
// of the request's URLs. It is the offline fallback when version resolution
// cannot reach the upstream.
func cachedRefCommit(cache *ObjectCache, urls []string, ref string) (string, string, bool) {
	if ref == "" {
		return "", "", false
	}
	for _, url := range urls {
		if commit, localRef, ok := cache.CachedRefCommit(url, ref); ok {
			return commit, localRef, true
		}
	}
	return "", "", false
}

// offlineRefMatch reports whether an existing tree's recorded identity may
// stand in for the request when the remote is unreachable. A changed URL list
// means the recorded tree may not be the requested source.
func offlineRefMatch(state *TreeState, req SourceRequest) bool {
	if len(req.URLs) > 0 && !sameURLs(state.URLs, req.URLs) {
		return false
	}
	if req.Ref == "" {
		return true
	}
	return state.Ref == req.Ref && state.Version == req.Version
}

// materialize replaces the working tree with a fresh checkout of commit,
// cloning depth 1 from the first reachable URL. A tree already at the target
// commit from the same URLs is restored in place (reset + clean) instead,
// which keeps the resolver-to-build handoff for patched packages off the
// network; a changed upstream URL always re-clones.
func (m *SourceManager) materialize(req SourceRequest, root, srcDir string, state *TreeState, commit, localRef string) (string, string, error) {
	if err := m.context().Err(); err != nil {
		return "", "", err
	}
	if m.treeHead(srcDir) == commit && (state == nil || len(req.URLs) == 0 || sameURLs(state.URLs, req.URLs)) {
		if err := m.invalidateState(root); err != nil {
			return "", "", fmt.Errorf("invalidate tree identity for %s: %w", req.Key, err)
		}
		if err := m.restoreTree(req, srcDir, commit); err != nil {
			return "", "", err
		}
		return firstURL(stateURLs(state), req.URLs), commit, nil
	}

	tmp := srcDir + ".tmp"
	fs.RemoveIfExists(tmp)
	defer fs.RemoveIfExists(tmp)

	var lastErr error
	for _, url := range req.URLs {
		if err := m.context().Err(); err != nil {
			return "", "", err
		}
		fs.RemoveIfExists(tmp)
		vlog.Info("  %s: preparing source %s from %s", req.Key, ShortCommit(commit), url)
		actual, err := m.cloneTreeAt(url, tmp, req, commit, localRef)
		if err != nil {
			if ctxErr := m.context().Err(); ctxErr != nil {
				return "", "", ctxErr
			}
			lastErr = err
			continue
		}
		if req.Submodules {
			if err := m.git().InitSubmodules(m.context(), tmp, req.Offline); err != nil {
				if ctxErr := m.context().Err(); ctxErr != nil {
					return "", "", ctxErr
				}
				lastErr = fmt.Errorf("init submodules for %s: %w", req.Key, err)
				continue
			}
		}
		if err := m.context().Err(); err != nil {
			return "", "", err
		}
		if err := fs.EnsureParentDir(srcDir); err != nil {
			return "", "", err
		}
		// Invalidate the identity before destroying the old tree: a crash
		// between here and the state write must force a clean re-materialization.
		if err := m.invalidateState(root); err != nil {
			return "", "", fmt.Errorf("invalidate tree identity for %s: %w", req.Key, err)
		}
		if err := fs.RemoveAll(srcDir); err != nil {
			return "", "", err
		}
		if err := fs.RenameRetry(tmp, srcDir); err != nil {
			return "", "", fmt.Errorf("publish tree %s: %w", srcDir, err)
		}
		return url, actual, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no git URL configured")
	}
	return "", "", fmt.Errorf("materialize %s at %s: %w", req.Key, ShortCommit(commit), lastErr)
}

func (m *SourceManager) cloneTreeAt(url, dir string, req SourceRequest, commit, localRef string) (string, error) {
	switch {
	case validCommitID(req.Ref) || (req.Ref == "" && req.Commit != ""):
		return m.cloneCommitTree(url, dir, commit, req.Offline)
	case req.Ref == "":
		if req.Offline {
			return "", fmt.Errorf("offline mode: cannot clone HEAD of %s without network", url)
		}
		return m.cloneHeadTree(url, dir)
	default:
		return m.cloneRefTree(url, dir, req, commit, localRef)
	}
}

// cloneCommitTree fetches exactly commit at depth 1. It prefers the shared
// object cache, which serves the commit locally without touching the upstream;
// on a cache miss it fetches from the source. Servers without
// allowReachableSHA1InWant cannot serve arbitrary commits; those fall back to
// a full clone, which is slow but correct.
func (m *SourceManager) cloneCommitTree(url, dir, commit string, offline bool) (string, error) {
	if offline {
		if !m.cache.Enabled() || !m.cache.Has(url, commit) {
			return "", fmt.Errorf("offline mode: commit %s for %s is not in object cache", ShortCommit(commit), url)
		}
		return m.checkoutCachedTree(url, dir, "refs/vmake/"+commit, commit)
	}
	if m.cache.Enabled() {
		if err := m.cache.EnsureCommit(m.context(), url, commit); err == nil {
			if actual, err := m.checkoutCachedTree(url, dir, "refs/vmake/"+commit, commit); err == nil {
				return actual, nil
			} else {
				vlog.Info("  git object cache: checkout %s from %s failed, fetching from upstream: %v", ShortCommit(commit), url, err)
			}
			fs.RemoveIfExists(dir)
		} else if ctxErr := m.context().Err(); ctxErr != nil {
			return "", ctxErr
		} else {
			vlog.Debug("  git object cache: %s not cached for %s: %v", ShortCommit(commit), url, err)
		}
	}
	if err := m.git().FetchShallowCommit(m.context(), url, dir, commit); err != nil {
		if ctxErr := m.context().Err(); ctxErr != nil {
			return "", ctxErr
		}
		fs.RemoveIfExists(dir)
		if err := m.git().CloneFull(m.context(), url, dir); err != nil {
			return "", err
		}
	}
	if err := CheckoutDetachContext(m.context(), dir, commit); err != nil {
		return "", err
	}
	return commit, nil
}

// cloneHeadTree clones the default-branch tip of url with depth 1. Version
// discovery is always a network operation, but the resolved commit is recorded
// in the shared cache so later lock-pinned builds can reuse it offline.
func (m *SourceManager) cloneHeadTree(url, dir string) (string, error) {
	if err := m.git().CloneShallow(m.context(), url, dir); err != nil {
		return "", err
	}
	actual := m.treeHead(dir)
	if actual == "" {
		return "", fmt.Errorf("clone %s: cannot resolve HEAD", url)
	}
	if err := CheckoutDetachContext(m.context(), dir, actual); err != nil {
		return "", err
	}
	if m.cache.Enabled() {
		if err := m.cache.RecordCommit(m.context(), url, actual); err != nil {
			vlog.Debug("  git object cache: %s not recorded for %s: %v", ShortCommit(actual), url, err)
		}
	}
	return actual, nil
}

// cloneRefTree fetches a tag or branch at depth 1 and verifies that a lock
// commit still resolves to the same commit. The ref is served from the shared
// object cache when possible so a cache hit never touches the upstream.
func (m *SourceManager) cloneRefTree(url, dir string, req SourceRequest, commit, localRef string) (string, error) {
	if req.Offline {
		if commit != "" && m.cache.Enabled() && m.cache.Has(url, commit) {
			return m.cloneCommitTree(url, dir, commit, true)
		}
		return "", fmt.Errorf("offline mode: ref %s for %s is not in object cache", req.Ref, url)
	}
	if localRef == "" {
		// A lock-pinned request knows the commit but not the namespace. Prefer
		// the cache's recorded mapping (no network); only probe the source when
		// the commit is not already cached, so an offline cached build never
		// blocks on upstream and an uncached build still records the tag ref.
		if cached, ok := m.cache.CachedRef(url, req.Ref, commit); ok {
			localRef = cached
		} else if !m.cache.Has(url, commit) {
			if _, detected, err := m.git().ResolveRemoteRefOne(m.context(), url, req.Ref); err == nil {
				localRef = detected
			} else if ctxErr := m.context().Err(); ctxErr != nil {
				return "", ctxErr
			}
		}
	}
	if localRef == "" {
		return m.cloneCommitTree(url, dir, commit, false)
	}
	if m.cache.Enabled() {
		if err := m.cache.EnsureRef(m.context(), url, localRef, commit); err == nil {
			target := localRef
			if strings.HasPrefix(localRef, "refs/heads/") {
				target = "refs/remotes/origin/" + strings.TrimPrefix(localRef, "refs/heads/")
			}
			if actual, err := m.checkoutCachedTree(url, dir, "+"+localRef+":"+target, commit); err == nil {
				if req.Commit != "" && actual != req.Commit {
					return "", fmt.Errorf("%s resolves to %s, lock expects %s; run 'vmake deps update' to re-resolve", req.Ref, ShortCommit(actual), ShortCommit(req.Commit))
				}
				return actual, nil
			} else {
				vlog.Info("  git object cache: checkout %s from %s failed, fetching from upstream: %v", localRef, url, err)
			}
			fs.RemoveIfExists(dir)
		} else if ctxErr := m.context().Err(); ctxErr != nil {
			return "", ctxErr
		} else if m.cache.Has(url, commit) {
			// The ref could not be refreshed (for example the upstream is
			// unreachable) but its commit is already cached: materialize from
			// the anchor. The content is correct; only the tag is missing.
			if actual, cerr := m.cloneCommitTree(url, dir, commit, false); cerr == nil {
				return actual, nil
			} else {
				vlog.Info("  git object cache: commit-only checkout of %s from %s failed, fetching from upstream: %v", ShortCommit(commit), url, cerr)
				fs.RemoveIfExists(dir)
			}
		} else {
			vlog.Debug("  git object cache: %s not cached for %s: %v", localRef, url, err)
		}
	}
	rev, err := m.git().FetchShallowRef(m.context(), url, dir, localRef, commit)
	if err != nil {
		return "", err
	}
	actual, err := revParseCommitContext(m.context(), dir, rev)
	if err != nil {
		return "", err
	}
	if req.Commit != "" && actual != req.Commit {
		return "", fmt.Errorf("%s resolves to %s, lock expects %s; run 'vmake deps update' to re-resolve", req.Ref, ShortCommit(actual), ShortCommit(req.Commit))
	}
	if err := CheckoutDetachContext(m.context(), dir, actual); err != nil {
		return "", err
	}
	return actual, nil
}

// checkoutCachedTree builds dir as a depth-1 working tree fetched from the
// shared object cache, returning the commit the fetched objects resolve to.
// origin still points at the upstream url (set by initRepoContext), so the
// file:// cache only supplies objects while the tree stays shallow,
// single-commit and self-contained.
func (m *SourceManager) checkoutCachedTree(url, dir, spec, commit string) (string, error) {
	if err := initRepoContext(m.context(), url, dir); err != nil {
		return "", err
	}
	cacheURL := RepoFileURL(m.cache.RepoDir(url))
	// Hold the cache lock across the fetch: a concurrent rebuild, Remove or
	// future prune is otherwise free to delete the repository mid-read.
	err := m.cache.withLock(m.context(), url, func() error {
		return fetchShallowFromContext(m.context(), dir, cacheURL, spec)
	})
	if err != nil {
		return "", err
	}
	actual, err := revParseCommitContext(m.context(), dir, commit)
	if err != nil {
		return "", err
	}
	if err := CheckoutDetachContext(m.context(), dir, actual); err != nil {
		return "", err
	}
	return actual, nil
}

// restoreTree resets a working tree to commit, discarding earlier patch
// application and untracked leftovers without touching the network. This is
// the path taken when the resolver materialized a clean tree and the build
// phase asks for the same commit with patches.
func (m *SourceManager) restoreTree(req SourceRequest, srcDir, commit string) error {
	if err := CheckoutDetachContext(m.context(), srcDir, commit); err != nil {
		return fmt.Errorf("reset %s for %s: %w", ShortCommit(commit), req.Key, err)
	}
	if err := gitRunContext(m.context(), srcDir, []string{"clean", "-fdx"}, 0); err != nil {
		return fmt.Errorf("clean %s for %s: %w", ShortCommit(commit), req.Key, err)
	}
	if req.Submodules {
		vlog.Info("  %s: updating submodules in %s", req.Key, srcDir)
		if err := m.git().InitSubmodules(m.context(), srcDir, req.Offline); err != nil {
			return fmt.Errorf("init submodules for %s: %w", req.Key, err)
		}
	}
	return nil
}

func stateURLs(state *TreeState) []string {
	if state == nil {
		return nil
	}
	return state.URLs
}

func (m *SourceManager) invalidateState(root string) error {
	if err := m.validateManagedPath(root); err != nil {
		return err
	}
	if err := os.Remove(m.statePath(root)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (m *SourceManager) ClearPatchState(root string) error {
	return m.invalidateState(root)
}

func (m *SourceManager) FinishPatchSet(root, hash string) error {
	if err := m.validateManagedPath(root); err != nil {
		return err
	}
	state, err := m.ReadState(root)
	if err != nil {
		return err
	}
	if state == nil || hash == "" || state.PatchHash != hash {
		return fmt.Errorf("source identity changed while applying patches in %s", root)
	}
	state.PatchesApplied = true
	return jsonio.Save(m.statePath(root), state)
}

func (m *SourceManager) HasTreeCommitFromURLs(key, commit string, urls []string) bool {
	if commit == "" {
		return false
	}
	root, err := m.treePath(key)
	if err != nil {
		return false
	}
	st, err := m.ReadState(root)
	if err != nil || st == nil || st.Commit != commit {
		return false
	}
	if len(urls) > 0 && !sameURLs(st.URLs, urls) {
		return false
	}
	return m.CommitAt(root) == commit
}

// ShortCommit shortens a commit id for logs and errors.
func ShortCommit(c string) string {
	if len(c) > 12 {
		return c[:12]
	}
	return c
}

// PatchSetHash summarizes a package's declared patch set. Paths are hashed in
// declaration order — patches form a series and usually do not commute, so
// application must land on the same content for a given hash. It feeds the
// remote BuildKey and the materialized tree identity (patch changes recreate
// the tree instead of stacking on stale modifications).
func PatchSetHash(pkg *api.Package) (string, error) {
	patches := pkg.GetPatches()
	if len(patches) == 0 {
		return "", nil
	}
	h := sha256.New()
	for _, p := range patches {
		data, err := os.ReadFile(filepath.Join(pkg.RecipeDir(), p))
		if err != nil {
			return "", fmt.Errorf("read patch %s for %s: %w", p, pkg.FullName(), err)
		}
		fmt.Fprintf(h, "%s\x00", p)
		h.Write(data)
		h.Write([]byte("\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}

// IsLocalGitURL reports whether url points at a local filesystem repository,
// which is refreshed on every build instead of being cached once.
func IsLocalGitURL(url string) bool {
	if strings.HasPrefix(url, "file://") {
		return true
	}
	if strings.Contains(url, "://") {
		return false
	}
	if idx := strings.Index(url, ":"); idx >= 0 && strings.Contains(url[:idx], "@") {
		return false
	}
	return true
}

// PackageTreeKey is the tree key for a repo/package pair. Local SetGit
// packages use the "local" namespace.
func PackageTreeKey(repoName, pkgName string) string {
	if repoName == "" {
		return filepath.ToSlash(filepath.Join("local", pkgName))
	}
	return repoName + "/" + pkgName
}
