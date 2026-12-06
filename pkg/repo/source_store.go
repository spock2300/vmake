package repo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	internalfs "github.com/spock2300/vmake/internal/fs"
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
func CanonicalSourceKey(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return ""
	}
	clean := filepath.ToSlash(trimmed)
	if strings.HasPrefix(clean, "//") {
		rel := strings.Trim(strings.TrimPrefix(clean, "//"), "/")
		return "local/" + canonicalSegment(rel)
	}
	parts := strings.Split(strings.Trim(clean, "/"), "/")
	if len(parts) >= 2 && parts[0] == "local" {
		rest := strings.Join(parts[1:], "/")
		return "local/" + rest
	}
	if len(parts) > 2 {
		// Container + member: <repo>/<mod>/<member...> -> <repo>/<mod>__<member-slug>
		return parts[0] + "/" + parts[1] + "__" + canonicalSegment(strings.Join(parts[2:], "/"))
	}
	return strings.Join(parts, "/")
}

func canonicalSegment(rel string) string {
	rel = strings.Trim(filepath.ToSlash(rel), "/")
	if rel == "" || rel == "." {
		rel = "root"
	}
	sum := sha256.Sum256([]byte(rel))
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

func (s *SourceStore) treeRoot(key string) (string, error) {
	if s == nil || s.mgr == nil {
		return "", fmt.Errorf("source store is nil")
	}
	canon := CanonicalSourceKey(key)
	if canon == "" {
		return "", fmt.Errorf("invalid source key %q", key)
	}
	rel := filepath.Clean(filepath.Join("src", filepath.FromSlash(canon)))
	if rel == "." || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("invalid source key %q", key)
	}
	return filepath.Join(s.mgr.depDir, rel), nil
}

// TreeRoot returns the directory holding src/ and state.json for key.
func (s *SourceStore) TreeRoot(key string) string {
	root, err := s.treeRoot(key)
	if err != nil {
		return ""
	}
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
	if s == nil || s.mgr == nil {
		return ""
	}
	canon := CanonicalSourceKey(key)
	if canon == "" {
		return ""
	}
	rel := filepath.Clean(filepath.Join("out", filepath.FromSlash(canon)))
	if rel == "." || !filepath.IsLocal(rel) {
		return ""
	}
	return filepath.Join(s.mgr.depDir, rel)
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

func (s *SourceStore) HasTreeCommitFromURLs(key, commit string, urls []string) bool {
	if commit == "" {
		return false
	}
	root, err := s.treeRoot(key)
	if err != nil {
		return false
	}
	st, err := s.mgr.ReadState(root)
	if err != nil || st == nil || st.Commit != commit {
		return false
	}
	if len(urls) > 0 && !sameURLs(st.URLs, urls) {
		return false
	}
	return s.mgr.CommitAt(root) == commit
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
	if mode == ReleaseSource || mode == ReleaseAll {
		root, err := s.treeRoot(key)
		if err != nil {
			return err
		}
		if err := s.mgr.CleanMaterializedSourceAt(root); err != nil {
			return err
		}
		if mode == ReleaseAll {
			if err := s.mgr.validateManagedPath(root); err != nil {
				return err
			}
			if err := internalfs.RemoveAll(root); err != nil {
				return err
			}
		}
	}
	if mode == ReleaseOutputs || mode == ReleaseAll {
		outDir := s.OutputDir(key)
		if outDir != "" {
			if err := s.mgr.validateManagedPath(outDir); err != nil {
				return err
			}
			if err := internalfs.RemoveAll(outDir); err != nil {
				return err
			}
		}
		// If key is a container (<repo>/<mod>), also remove sibling member outputs (<repo>/<mod>__*).
		if canon := CanonicalSourceKey(key); !strings.Contains(canon, "__") && strings.Contains(canon, "/") {
			parent := filepath.Join(s.mgr.depDir, "out", filepath.Dir(filepath.FromSlash(canon)))
			prefix := filepath.Base(filepath.FromSlash(canon)) + "__"
			if entries, err := os.ReadDir(parent); err == nil {
				for _, entry := range entries {
					if entry.IsDir() && strings.HasPrefix(entry.Name(), prefix) {
						child := filepath.Join(parent, entry.Name())
						if err := s.mgr.validateManagedPath(child); err != nil {
							return err
						}
						if err := internalfs.RemoveAll(child); err != nil {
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
	if err := s.mgr.validateManagedPath(outRoot); err != nil {
		return err
	}
	return internalfs.RemoveAll(outRoot)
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
	sort.Strings(keys)
	return keys, nil
}
