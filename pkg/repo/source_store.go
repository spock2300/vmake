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

	"github.com/spock2300/vmake/internal/pathseg"
	"github.com/spock2300/vmake/internal/storage"
)

type SourceSpecKind uint8

const (
	SourceSpecInPlace SourceSpecKind = iota
	SourceSpecGit
)

type SourceSpec struct {
	Kind        SourceSpecKind
	Key         string
	InPlace     string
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

type SourceHandle struct {
	Root         string
	Dir          string
	URL          string
	Commit       string
	Materialized bool
}

type ReleaseMode uint8

const (
	ReleaseSource ReleaseMode = iota
	ReleaseOutputs
	ReleaseAll
)

// SourceStore is the deep module owning source materialization, shared Git
// object caching, per-tree locking, state.json identity, and .vmake_deps
// layout. Callers work with orthogonal RecipeDir and SourceSpec (InPlace | Git)
// without concatenating .vmake_deps paths.
//
// Unified on-disk layout:
//
//	.vmake_deps/src/<canonical-key>/src          shallow working tree
//	.vmake_deps/src/<canonical-key>/state.json   materialization identity
//	.vmake_deps/out/<canonical-key>/<buildKey>/  per-build outputs (remote packages)
type SourceStore struct {
	mgr *SourceManager
}

func NewSourceStore(depDir, cacheDir string) *SourceStore {
	return &SourceStore{mgr: NewSourceManager(depDir, cacheDir)}
}

func NewSourceStoreFromManager(mgr *SourceManager) *SourceStore {
	return &SourceStore{mgr: mgr}
}

func (s *SourceStore) WithContext(ctx context.Context) *SourceStore {
	s.mgr.WithContext(ctx)
	return s
}

func (s *SourceStore) WithSession(session *storage.Session) *SourceStore {
	s.mgr.WithSession(session)
	return s
}

func (s *SourceStore) Manager() *SourceManager {
	return s.mgr
}

func (s *SourceStore) DepDir() string {
	if s == nil || s.mgr == nil {
		return ""
	}
	return s.mgr.depDir
}

// CanonicalSourceKey normalizes a package or container ID into a safe,
// collision-free relative key under .vmake_deps/src/ and .vmake_deps/out/.
// Invalid or non-portable keys return the empty string.
func CanonicalSourceKey(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" || trimmed != key {
		return ""
	}
	if strings.ContainsRune(trimmed, '\\') {
		return ""
	}
	if strings.HasPrefix(trimmed, "//") {
		rel := strings.TrimPrefix(trimmed, "//")
		if rel == "" {
			return "local/" + canonicalSegment("")
		}
		if strings.HasPrefix(rel, "/") || strings.HasSuffix(rel, "/") || strings.Contains(rel, "//") {
			return ""
		}
		for _, seg := range strings.Split(rel, "/") {
			if err := pathseg.Validate(seg); err != nil {
				return ""
			}
		}
		return "local/" + canonicalSegment(rel)
	}
	if strings.HasPrefix(trimmed, "/") || strings.HasSuffix(trimmed, "/") || strings.Contains(trimmed, "//") {
		return ""
	}
	parts := strings.Split(trimmed, "/")
	for _, part := range parts {
		if err := pathseg.Validate(part); err != nil {
			return ""
		}
	}
	if len(parts) > 2 {
		// Container + member: <repo>/<mod>/<member...> -> <repo>/<mod>__<member-slug>
		return parts[0] + "/" + parts[1] + "__" + canonicalSegment(strings.Join(parts[2:], "/"))
	}
	return strings.Join(parts, "/")
}

func NativeMemberSourceKey(name string) string {
	if strings.Count(name, "/") == 1 {
		return name + "__" + canonicalSegment("")
	}
	return name
}

func canonicalSegment(rel string) string {
	rel = strings.Trim(filepath.ToSlash(rel), "/")
	if rel == "." {
		rel = ""
	}
	sum := sha256.Sum256([]byte(rel))
	if rel == "" {
		rel = "root"
	}
	var b strings.Builder
	for _, r := range rel {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	prefix := b.String()
	if len(prefix) > 24 {
		prefix = prefix[:24]
	}
	return prefix + "-" + hex.EncodeToString(sum[:8])
}

func (s *SourceStore) scopedDir(area, key string) (string, error) {
	if s == nil || s.mgr == nil {
		return "", fmt.Errorf("source store is nil")
	}
	if area != "src" && area != "out" {
		return "", fmt.Errorf("invalid source area %q", area)
	}
	canon := CanonicalSourceKey(key)
	if canon == "" {
		return "", fmt.Errorf("invalid source key %q", key)
	}
	for _, seg := range strings.Split(canon, "/") {
		if err := pathseg.Validate(seg); err != nil {
			return "", fmt.Errorf("invalid source key %q: %v", key, err)
		}
	}
	rel := filepath.Clean(filepath.Join(area, filepath.FromSlash(canon)))
	if rel == "." || !filepath.IsLocal(rel) || (rel != area && !strings.HasPrefix(rel, area+string(filepath.Separator))) {
		return "", fmt.Errorf("invalid source key %q", key)
	}
	base := filepath.Join(s.mgr.depDir, area)
	full := filepath.Join(s.mgr.depDir, rel)
	relToBase, err := filepath.Rel(base, full)
	if err != nil || relToBase == "." || relToBase == ".." || !filepath.IsLocal(relToBase) {
		return "", fmt.Errorf("invalid source key %q", key)
	}
	return full, nil
}

func (s *SourceStore) treeRoot(key string) (string, error) {
	return s.scopedDir("src", key)
}

// TreeRoot returns the directory holding src/ and state.json for key.
func (s *SourceStore) TreeRoot(key string) string {
	root, _ := s.treeRoot(key)
	return root
}

// SourceDir returns the working tree path (.vmake_deps/src/<key>/src) for key.
func (s *SourceStore) SourceDir(key string) string {
	root := s.TreeRoot(key)
	if root == "" {
		return ""
	}
	return filepath.Join(root, "src")
}

// OutputDir returns the per-package output base (.vmake_deps/out/<key>) for key.
func (s *SourceStore) OutputDir(key string) string {
	dir, _ := s.scopedDir("out", key)
	return dir
}

// PackageOutputDir returns the build-key-specific output dir (.vmake_deps/out/<key>/<keyDir>).
func (s *SourceStore) PackageOutputDir(key, keyDir string) string {
	base := s.OutputDir(key)
	if base == "" {
		return ""
	}
	return filepath.Join(base, keyDir)
}

func (s *SourceStore) requestFor(spec SourceSpec) (SourceRequest, error) {
	root, err := s.treeRoot(spec.Key)
	if err != nil {
		return SourceRequest{}, err
	}
	return SourceRequest{
		Key:         spec.Key,
		Root:        root,
		URLs:        spec.URLs,
		Version:     spec.Version,
		Ref:         spec.Ref,
		Commit:      spec.Commit,
		PatchHash:   spec.PatchHash,
		Submodules:  spec.Submodules,
		Refresh:     spec.Refresh,
		ResolveOnly: spec.ResolveOnly,
		Offline:     spec.Offline,
	}, nil
}

func (s *SourceStore) WouldMaterialize(spec SourceSpec) bool {
	if spec.Kind == SourceSpecInPlace {
		return false
	}
	req, err := s.requestFor(spec)
	if err != nil {
		return true
	}
	return s.mgr.WouldMaterialize(req)
}

func (s *SourceStore) Materialize(spec SourceSpec) (SourceHandle, error) {
	if spec.Kind == SourceSpecInPlace {
		if spec.InPlace == "" {
			return SourceHandle{}, fmt.Errorf("in-place source %q has no directory", spec.Key)
		}
		return SourceHandle{
			Root:         spec.InPlace,
			Dir:          spec.InPlace,
			Commit:       spec.Commit,
			Materialized: false,
		}, nil
	}
	req, err := s.requestFor(spec)
	if err != nil {
		return SourceHandle{}, err
	}
	res, err := s.mgr.EnsureSource(req)
	if err != nil {
		return SourceHandle{}, err
	}
	return SourceHandle{
		Root:         res.Root,
		Dir:          res.SrcDir,
		URL:          res.URL,
		Commit:       res.Commit,
		Materialized: res.Materialized,
	}, nil
}

func (s *SourceStore) ReadState(key string) (*TreeState, error) {
	root, err := s.treeRoot(key)
	if err != nil {
		return nil, err
	}
	return s.mgr.ReadState(root)
}

func (s *SourceStore) CommitFor(key string) string {
	root, err := s.treeRoot(key)
	if err != nil {
		return ""
	}
	return s.mgr.CommitAt(root)
}

func (s *SourceStore) FinishPatchSet(key, hash string) error {
	root, err := s.treeRoot(key)
	if err != nil {
		return err
	}
	return s.mgr.FinishPatchSet(root, hash)
}

func (s *SourceStore) Release(key string, mode ReleaseMode) error {
	if s == nil || s.mgr == nil {
		return fmt.Errorf("source store is nil")
	}
	canon := CanonicalSourceKey(key)
	if canon == "" {
		return fmt.Errorf("invalid source key %q", key)
	}
	if mode == ReleaseSource || mode == ReleaseAll {
		root, err := s.treeRoot(key)
		if err != nil {
			return err
		}
		if err := s.mgr.CleanMaterializedSourceAt(root); err != nil {
			return err
		}
		if mode == ReleaseAll {
			if err := s.mgr.removeManaged(root); err != nil {
				return err
			}
		}
	}
	if mode == ReleaseOutputs || mode == ReleaseAll {
		outDir, err := s.scopedDir("out", key)
		if err != nil {
			return err
		}
		if err := s.mgr.removeManaged(outDir); err != nil {
			return err
		}
		// If key is a container (<repo>/<mod>), also remove sibling member outputs (<repo>/<mod>__*).
		if !strings.Contains(canon, "__") && strings.Contains(canon, "/") {
			parent := filepath.Join(s.mgr.depDir, "out", filepath.Dir(filepath.FromSlash(canon)))
			prefix := filepath.Base(filepath.FromSlash(canon)) + "__"
			if entries, err := os.ReadDir(parent); err == nil {
				for _, entry := range entries {
					if entry.IsDir() && strings.HasPrefix(entry.Name(), prefix) {
						if err := s.mgr.removeManaged(filepath.Join(parent, entry.Name())); err != nil {
							return err
						}
					}
				}
			}
		}
	}
	return nil
}

// ReleaseOutputsAll removes every per-build output directory under .vmake_deps/out/
// while preserving all materialized source trees under .vmake_deps/src/.
func (s *SourceStore) ReleaseOutputsAll() error {
	if s == nil || s.mgr == nil || s.mgr.depDir == "" {
		return nil
	}
	outRoot := filepath.Join(s.mgr.depDir, "out")
	if _, err := os.Stat(outRoot); os.IsNotExist(err) {
		return nil
	}
	return s.mgr.removeManaged(outRoot)
}

// ListMaterialized returns sorted canonical keys of every materialized working
// tree currently under .vmake_deps/src/.
func (s *SourceStore) ListMaterialized() ([]string, error) {
	if s == nil || s.mgr == nil || s.mgr.depDir == "" {
		return nil, nil
	}
	srcRoot := filepath.Join(s.mgr.depDir, "src")
	if _, err := os.Stat(srcRoot); os.IsNotExist(err) {
		return nil, nil
	}
	var keys []string
	err := filepath.WalkDir(srcRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() && d.Name() == "src" && path != srcRoot {
			parent := filepath.Dir(path)
			rel, err := filepath.Rel(srcRoot, parent)
			if err == nil && rel != "." {
				keys = append(keys, filepath.ToSlash(rel))
			}
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(keys)
	return keys, nil
}

// OwnerRefFromSourceKey extracts the top-level "<repo>/<owner>" package or
// container reference from a package/container ID or CanonicalSourceKey. It
// strips only canonical "__<slug>-<16hex>" member suffixes so owner names
// containing "__" remain intact, and rejects local "//..." or "local/..." keys.
func OwnerRefFromSourceKey(raw string) (string, bool) {
	if raw == "" || strings.HasPrefix(raw, "//") || strings.HasPrefix(raw, "local/") {
		return "", false
	}
	repoName, rest, ok := strings.Cut(raw, "/")
	if !ok || repoName == "" || rest == "" {
		return "", false
	}
	if err := pathseg.Validate(repoName); err != nil {
		return "", false
	}
	owner, _, _ := strings.Cut(rest, "/")
	owner = stripCanonicalMemberSuffix(owner)
	if owner == "" {
		return "", false
	}
	if err := pathseg.Validate(owner); err != nil {
		return "", false
	}
	return repoName + "/" + owner, true
}

func stripCanonicalMemberSuffix(seg string) string {
	idx := strings.LastIndex(seg, "__")
	if idx <= 0 {
		return seg
	}
	suffix := seg[idx+2:]
	dash := strings.LastIndexByte(suffix, '-')
	if dash <= 0 || len(suffix)-dash-1 != 16 {
		return seg
	}
	for _, r := range suffix[dash+1:] {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return seg
		}
	}
	return seg[:idx]
}

// ListRemoteOwners returns sorted, deduplicated "<repo>/<owner>" references
// currently present under .vmake_deps/src/ or .vmake_deps/out/.
func (s *SourceStore) ListRemoteOwners() ([]string, error) {
	if s == nil || s.mgr == nil || s.mgr.depDir == "" {
		return nil, nil
	}
	seen := make(map[string]struct{})
	if keys, err := s.ListMaterialized(); err == nil {
		for _, key := range keys {
			if ref, ok := OwnerRefFromSourceKey(key); ok {
				seen[ref] = struct{}{}
			}
		}
	}
	outRoot := filepath.Join(s.mgr.depDir, "out")
	if repoEntries, err := os.ReadDir(outRoot); err == nil {
		for _, repoEntry := range repoEntries {
			if !repoEntry.IsDir() || repoEntry.Name() == "local" {
				continue
			}
			pkgEntries, err := os.ReadDir(filepath.Join(outRoot, repoEntry.Name()))
			if err != nil {
				continue
			}
			for _, pkgEntry := range pkgEntries {
				if !pkgEntry.IsDir() {
					continue
				}
				if ref, ok := OwnerRefFromSourceKey(repoEntry.Name() + "/" + pkgEntry.Name()); ok {
					seen[ref] = struct{}{}
				}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for ref := range seen {
		out = append(out, ref)
	}
	slices.Sort(out)
	return out, nil
}
