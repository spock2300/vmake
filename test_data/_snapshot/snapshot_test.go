package snapshot

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

const (
	snapshotDir  = "test_data/_snapshot"
	updateEnvKey = "VMAKE_SNAPSHOT_UPDATE"
)

// baselineDirName is per-OS: artifact names, path separators, toolchain paths
// and the contents of compile_commands.json are all OS-specific, so Windows and
// macOS baselines are stored alongside the Unix ones rather than replacing them.
func baselineDirName() string {
	switch runtime.GOOS {
	case "windows":
		return "baseline-windows"
	case "darwin":
		return "baseline-darwin"
	}
	return "baseline"
}

var (
	skipProjects = map[string]bool{
		"07_subbuild_codegen": true,
		"08_with_package":     true,
		"09_with_curl":        true,
		"10_local_repo":       true,
	}
	// ELF-only fixtures need GNU ld, GNU binutils and ELF symbol policies.
	skipProjectsDarwin = map[string]bool{
		"12_rtos_simulate":  true,
		"22_version_script": true,
		"23_link_strategy":  true,
		"24_symbol_prefix":  true,
	}
	updateSnapshots = flag.Bool("update", false, "regenerate baseline snapshots")
)

type fileEntry struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	Hash string `json:"hash"`
}

type manifestEntry struct {
	Name    string `json:"name"`
	Source  string `json:"source"`
	Path    string `json:"path,omitempty"`
	URL     string `json:"url,omitempty"`
	Version string `json:"version,omitempty"`
	Ref     string `json:"ref,omitempty"`
}

type redactedManifest struct {
	Toolchain    string          `json:"toolchain"`
	Optimization string          `json:"optimization"`
	DebugInfo    bool            `json:"debugInfo"`
	Assertions   bool            `json:"assertions"`
	Packages     []manifestEntry `json:"packages"`
}

type snapshot struct {
	Project         string           `json:"project"`
	BuildArgs       []string         `json:"build_args"`
	Manifest        redactedManifest `json:"manifest"`
	InstallFiles    []fileEntry      `json:"install_files"`
	BuildFiles      []fileEntry      `json:"build_files"`
	SourceTreeHash  string           `json:"source_tree_hash,omitempty"`
	InstallTreeHash string           `json:"install_tree_hash"`
}

type project struct {
	name string
	dir  string
}

func projectRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot determine test file path")
	}
	dir := filepath.Dir(file)
	for {
		hasGoMod := false
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			hasGoMod = true
		}
		hasCmd := false
		if _, err := os.Stat(filepath.Join(dir, "cmd", "vmake")); err == nil {
			hasCmd = true
		}
		if hasGoMod && hasCmd {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("vmake repo root (with go.mod and cmd/vmake) not found walking upward from " + file)
		}
		dir = parent
	}
}

func hasBuildGo(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, "build.go")); err == nil {
		return true
	}
	found := false
	_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || found {
			return nil
		}
		if info.IsDir() {
			name := info.Name()
			if skipDirsForDiscovery[name] || strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if info.Name() == "build.go" {
			found = true
		}
		return nil
	})
	return found
}

var skipDirsForDiscovery = map[string]bool{
	"build": true, "install": true, "vmake_deps": true, "node_modules": true, "vendor": true,
}

func discoverProjects(t *testing.T, root string) []project {
	t.Helper()
	var projects []project
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read %s: %v", root, err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".") {
			continue
		}
		if skipProjects[name] || runtime.GOOS == "darwin" && skipProjectsDarwin[name] {
			continue
		}
		if skipDirsForDiscovery[name] {
			continue
		}
		dir := filepath.Join(root, name)
		if !hasBuildGo(dir) {
			continue
		}
		projects = append(projects, project{name: name, dir: dir})
	}
	return projects
}

type runEnv struct {
	root      string
	home      string
	vmakeHome string
	cache     string
	tmp       string
}

var inheritedGitLocators = []string{
	"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE", "GIT_SHALLOW_FILE", "GIT_GRAFT_FILE",
	"GIT_CONFIG", "GIT_CONFIG_COUNT", "GIT_CONFIG_PARAMETERS", "GIT_PREFIX", "GIT_QUARANTINE_PATH",
	"GIT_IMPLICIT_WORK_TREE",
}

func gitWorktreeAncestor(dir string) (string, error) {
	for current := dir; ; current = filepath.Dir(current) {
		if _, err := os.Lstat(filepath.Join(current, ".git")); err == nil {
			return current, nil
		} else if !os.IsNotExist(err) {
			return "", fmt.Errorf("inspect %s: %w", current, err)
		}
		if filepath.Dir(current) == current {
			return "", nil
		}
	}
}

func isolatedTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve snapshot temp dir: %v", err)
	}
	ancestor, err := gitWorktreeAncestor(dir)
	if err != nil {
		t.Fatalf("inspect snapshot temporary directory %s: %v", dir, err)
	}
	if ancestor != "" {
		t.Fatalf("snapshot temporary directory %s is inside Git worktree %s; set TMPDIR outside all Git worktrees", dir, ancestor)
	}
	return dir
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm())
		}
		if info.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			return os.Symlink(link, target)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported file type in seed repository: %s", path)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
}

func seedRepositories(src, dst string) error {
	entries, err := os.ReadDir(src)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == "subtest" {
			continue
		}
		if err := copyTree(filepath.Join(src, entry.Name()), filepath.Join(dst, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func newRunEnv(t *testing.T) runEnv {
	t.Helper()
	root := isolatedTempDir(t)
	run := runEnv{
		root:      root,
		home:      filepath.Join(root, "home"),
		vmakeHome: filepath.Join(root, "vmake-home"),
		cache:     filepath.Join(root, "cache"),
		tmp:       filepath.Join(root, "tmp"),
	}
	for _, dir := range []string{run.home, run.vmakeHome, run.cache, run.tmp} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if seed := os.Getenv("VMAKE_HOME"); seed != "" {
		if err := seedRepositories(filepath.Join(seed, "repos"), filepath.Join(run.vmakeHome, "repos")); err != nil {
			t.Fatalf("seed snapshot repositories from VMAKE_HOME=%s: %v", seed, err)
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if data, err := os.ReadFile(filepath.Join(home, ".gitconfig")); err == nil {
			if err := os.WriteFile(filepath.Join(run.home, ".gitconfig"), data, 0644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return run
}

func cleanInheritedGitEnv(base []string) []string {
	omit := make(map[string]bool, len(inheritedGitLocators))
	for _, key := range inheritedGitLocators {
		omit[key] = true
	}
	var env []string
	for _, entry := range base {
		key := entry
		if i := strings.Index(entry, "="); i >= 0 {
			key = entry[:i]
		}
		if !omit[key] {
			env = append(env, entry)
		}
	}
	return env
}

func commandEnv(run runEnv, extra ...string) []string {
	overrides := []string{
		"HOME=" + run.home,
		"USERPROFILE=" + run.home,
		"VMAKE_HOME=" + run.vmakeHome,
		"VMAKE_CACHE=" + run.cache,
		"VMAKE_TRUST_ALL=1",
		"TMPDIR=" + run.tmp,
		"TMP=" + run.tmp,
		"TEMP=" + run.tmp,
		"GOCACHE=" + filepath.Join(run.tmp, "go-cache"),
		"GIT_CEILING_DIRECTORIES=" + run.root,
	}
	overrides = append(overrides, extra...)
	return withEnvOverride(cleanInheritedGitEnv(os.Environ()), overrides...)
}

func liveVmakeState(t *testing.T) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "unavailable"
	}
	state := filepath.Join(home, ".vmake")
	if _, err := os.Lstat(state); os.IsNotExist(err) {
		return "absent"
	} else if err != nil {
		return "error:" + err.Error()
	}
	h := sha256.New()
	err = filepath.WalkDir(state, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(state, path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s\x00%s\x00", filepath.ToSlash(rel), info.Mode())
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			io.WriteString(h, target)
			return nil
		}
		if info.Mode().IsRegular() {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(h, f)
			closeErr := f.Close()
			if copyErr != nil {
				return copyErr
			}
			return closeErr
		}
		return nil
	})
	if err != nil {
		return "error:" + err.Error()
	}
	return hex.EncodeToString(h.Sum(nil))
}

func assertLiveVmakeUnchanged(t *testing.T) {
	t.Helper()
	before := liveVmakeState(t)
	t.Cleanup(func() {
		if after := liveVmakeState(t); after != before {
			t.Errorf("live $HOME/.vmake changed during snapshot run: %s -> %s", before, after)
		}
	})
}

func cleanProject(dir string) error {
	// Remove top-level artifacts
	patterns := []string{"build", "install", "vmake_deps", ".vmake_deps", ".vmake", ".cache", ".vmake-cache", "vmake.lock"}
	for _, p := range patterns {
		if err := os.RemoveAll(filepath.Join(dir, p)); err != nil {
			return err
		}
	}
	// Recursively remove nested build/install/deps/.vmake in subpackages
	return filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if !info.IsDir() {
			if isGeneratedSourceArtifact(info.Name()) {
				os.Remove(path)
			}
			return nil
		}
		name := info.Name()
		if name == "build" || name == "install" || name == "vmake_deps" || name == ".vmake_deps" || name == ".vmake" || name == ".cache" {
			os.RemoveAll(path)
			return filepath.SkipDir
		}
		return nil
	})
}

func isGeneratedSourceArtifact(name string) bool {
	switch name {
	case ".config", ".config.old", "vmlinux", "zImage", "u-boot.bin", "board.dtb", "_gen_dtb":
		return true
	default:
		return false
	}
}

func runVmake(t *testing.T, root string, run runEnv, dir string, args ...string) error {
	t.Helper()
	bin := filepath.Join(root, "vmake")
	if _, err := os.Stat(bin); err != nil {
		t.Fatalf("vmake binary not found at %s; run 'go build -o vmake ./cmd/vmake'", bin)
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = commandEnv(run)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Logf("vmake output:\n%s", string(out))
		return fmt.Errorf("vmake %s in %s: %w", strings.Join(args, " "), dir, err)
	}
	return nil
}

func runSetup(t *testing.T, root string, run runEnv, p project) error {
	t.Helper()
	if p.name != "25_subpackage" {
		return nil
	}
	bin := filepath.Join(root, "vmake")
	if _, err := os.Stat(bin); err != nil {
		t.Fatalf("vmake binary not found at %s; run 'go build -o vmake ./cmd/vmake'", bin)
	}
	cmd := exec.Command("sh", "setup.sh")
	cmd.Dir = p.dir
	cmd.Env = commandEnv(run, "VMAKE="+bin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Logf("setup output:\n%s", string(out))
		return fmt.Errorf("setup %s: %w", p.name, err)
	}
	return nil
}

func withEnvOverride(base []string, overrides ...string) []string {
	keys := make(map[string]bool)
	for _, o := range overrides {
		if i := strings.Index(o, "="); i >= 0 {
			keys[o[:i]] = true
		}
	}
	var env []string
	for _, e := range base {
		key := e
		if i := strings.Index(e, "="); i >= 0 {
			key = e[:i]
		}
		if !keys[key] {
			env = append(env, e)
		}
	}
	return append(env, overrides...)
}

func normalizeCompileCommands(data []byte, root string, run runEnv) []byte {
	if run.vmakeHome == "" || root == "" || !bytes.HasPrefix(bytes.TrimSpace(data), []byte("[")) {
		return data
	}
	type ccEntry struct {
		Directory string   `json:"directory"`
		Command   string   `json:"command"`
		Arguments []string `json:"arguments,omitempty"`
		File      string   `json:"file"`
	}
	var entries []ccEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return data
	}
	vmakeHomeClean := filepath.Clean(run.vmakeHome)
	vmakeHomePrefix := vmakeHomeClean + string(filepath.Separator)
	rootClean := filepath.Clean(root)
	rootPrefix := rootClean + string(filepath.Separator)
	changed := false
	for i := range entries {
		dir := filepath.Clean(entries[i].Directory)
		if dir != vmakeHomeClean && !strings.HasPrefix(dir, vmakeHomePrefix) {
			continue
		}
		for j, arg := range entries[i].Arguments {
			if !strings.HasPrefix(arg, "..") {
				continue
			}
			abs := filepath.Clean(filepath.Join(dir, filepath.FromSlash(arg)))
			if abs == rootClean || strings.HasPrefix(abs, rootPrefix) {
				absSlash := filepath.ToSlash(abs)
				entries[i].Arguments[j] = absSlash
				entries[i].Command = strings.ReplaceAll(entries[i].Command, arg, absSlash)
				changed = true
			}
		}
	}
	if !changed {
		return data
	}
	out, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return data
	}
	return out
}

func normalizeBytes(data []byte, root string, run runEnv) []byte {
	normalized := normalizeCompileCommands(data, root, run)
	normalized = bytes.ReplaceAll(normalized, []byte(root), []byte("<ROOT>"))
	if run.vmakeHome != "" {
		normalized = bytes.ReplaceAll(normalized, []byte(run.vmakeHome), []byte("<VMAKE_HOME>"))
	}
	if run.home != "" {
		normalized = bytes.ReplaceAll(normalized, []byte(run.home), []byte("<HOME>"))
	}
	home, err := os.UserHomeDir()
	if err == nil && home != "" && home != root {
		normalized = bytes.ReplaceAll(normalized, []byte(home), []byte("<HOME>"))
	}
	return normalized
}

func hashFile(path, root string, run runEnv) (string, int64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", 0, err
	}
	return artifactDigest(data, func(raw []byte) []byte {
		return normalizeBytes(raw, root, run)
	})
}

// canonicalSourcePerm ignores umask-dependent group/other permission bits so
// the same checkout hashes identically under local 0664 and CI 0644 modes,
// while preserving the executable-bit distinction.
func canonicalSourcePerm(mode os.FileMode) os.FileMode {
	if mode.Perm()&0111 != 0 {
		return 0755
	}
	return 0644
}

func projectSourceHash(t *testing.T, dir string) string {
	t.Helper()
	h := sha256.New()
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if entry.IsDir() {
			switch entry.Name() {
			case "build", "install", "vmake_deps", ".vmake_deps", ".vmake", ".cache", ".vmake-cache", ".fixture":
				return filepath.SkipDir
			}
			fmt.Fprintf(h, "dir\x00%s\x00", relSlash)
			return nil
		}
		if entry.Name() == "vmake.lock" || entry.Name() == ".gitignore" || isGeneratedSourceArtifact(entry.Name()) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "file\x00%s\x00%v\x00", relSlash, canonicalSourcePerm(info.Mode()))
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "link\x00%s\x00", filepath.ToSlash(target))
			return nil
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%d\x00", len(data))
		h.Write(data)
		return nil
	})
	if err != nil {
		t.Fatalf("hash source tree %s: %v", dir, err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func collectTree(root, base, subdir string, filter func(rel string) bool, run runEnv) ([]fileEntry, error) {
	var entries []fileEntry
	start := filepath.Join(base, subdir)
	err := filepath.Walk(start, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(start, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if filter != nil && !filter(rel) {
			return nil
		}
		h, size, err := hashFile(path, root, run)
		if err != nil {
			return err
		}
		entries = append(entries, fileEntry{Path: rel, Size: size, Hash: h})
		return nil
	})
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries, nil
}

func installFilter(rel string) bool {
	return rel != "manifest.json"
}

func buildFilter(rel string) bool {
	return rel == "compile_commands.json"
}

func redactManifest(path, root string, run runEnv) (redactedManifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return redactedManifest{}, err
	}
	var raw struct {
		Vmake        string `json:"vmake"`
		Toolchain    string `json:"toolchain"`
		Optimization string `json:"optimization"`
		DebugInfo    bool   `json:"debugInfo"`
		Assertions   bool   `json:"assertions"`
		Generated    string `json:"generated"`
		Packages     []struct {
			Name    string `json:"name"`
			Version string `json:"version"`
			Source  string `json:"source"`
			URL     string `json:"url"`
			Ref     string `json:"ref"`
			Path    string `json:"path"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return redactedManifest{}, err
	}
	r := redactedManifest{
		Toolchain:    raw.Toolchain,
		Optimization: raw.Optimization,
		DebugInfo:    raw.DebugInfo,
		Assertions:   raw.Assertions,
	}
	for _, p := range raw.Packages {
		e := manifestEntry{
			Name:   p.Name,
			Source: p.Source,
			Path:   p.Path,
			URL:    string(normalizeBytes([]byte(p.URL), root, run)),
		}
		if p.Source != "local" {
			e.Version = p.Version
			e.Ref = p.Ref
		}
		r.Packages = append(r.Packages, e)
	}
	return r, nil
}

func treeHash(files []fileEntry) string {
	var b bytes.Buffer
	for _, f := range files {
		fmt.Fprintf(&b, "%s %s\n", f.Path, f.Hash)
	}
	h := sha256.Sum256(b.Bytes())
	return hex.EncodeToString(h[:])
}

func takeSnapshot(t *testing.T, root string, run runEnv, p project) snapshot {
	t.Helper()
	manifestPath := filepath.Join(p.dir, "install", "manifest.json")
	manifest, err := redactManifest(manifestPath, root, run)
	if err != nil {
		t.Fatalf("redact manifest: %v", err)
	}
	installFiles, err := collectTree(root, p.dir, "install", installFilter, run)
	if err != nil {
		t.Fatalf("collect install tree: %v", err)
	}
	buildFiles, err := collectTree(root, p.dir, "build", buildFilter, run)
	if err != nil {
		t.Fatalf("collect build tree: %v", err)
	}
	return snapshot{
		Project:         p.name,
		BuildArgs:       []string{"build", "--install"},
		Manifest:        manifest,
		InstallFiles:    installFiles,
		BuildFiles:      buildFiles,
		InstallTreeHash: treeHash(installFiles),
	}
}

func baselinePath(root string, p project) string {
	return filepath.Join(root, snapshotDir, baselineDirName(), p.name+".json")
}

func loadBaseline(path string) (snapshot, error) {
	var s snapshot
	data, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, err
	}
	return s, nil
}

func saveBaseline(path string, s snapshot) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0644)
}

func shouldUpdate() bool {
	return *updateSnapshots || os.Getenv(updateEnvKey) == "1"
}

func diffFiles(label string, want, got []fileEntry) string {
	wantMap := make(map[string]fileEntry, len(want))
	for _, f := range want {
		wantMap[f.Path] = f
	}
	gotMap := make(map[string]fileEntry, len(got))
	for _, f := range got {
		gotMap[f.Path] = f
	}
	all := make(map[string]struct{}, len(want)+len(got))
	for k := range wantMap {
		all[k] = struct{}{}
	}
	for k := range gotMap {
		all[k] = struct{}{}
	}
	var paths []string
	for k := range all {
		paths = append(paths, k)
	}
	sort.Strings(paths)
	var b strings.Builder
	for _, p := range paths {
		w, ok1 := wantMap[p]
		g, ok2 := gotMap[p]
		switch {
		case !ok2:
			fmt.Fprintf(&b, "  [%s] missing: %s\n", label, p)
		case !ok1:
			fmt.Fprintf(&b, "  [%s] extra:   %s\n", label, p)
		case w.Hash != g.Hash:
			fmt.Fprintf(&b, "  [%s] changed: %s\n    want %s\n    got  %s\n", label, p, w.Hash[:12], g.Hash[:12])
		}
	}
	return b.String()
}

func diffManifest(want, got redactedManifest) string {
	w, _ := json.MarshalIndent(want, "", "  ")
	g, _ := json.MarshalIndent(got, "", "  ")
	if bytes.Equal(w, g) {
		return ""
	}
	return fmt.Sprintf("  manifest:\n    want %s\n    got  %s\n", w, g)
}

func runSnapshot(t *testing.T, root string, p project) {
	t.Helper()
	run := newRunEnv(t)
	if err := cleanProject(p.dir); err != nil {
		t.Fatalf("clean: %v", err)
	}
	t.Cleanup(func() {
		if err := cleanProject(p.dir); err != nil {
			t.Logf("post-run clean %s: %v", p.dir, err)
		}
	})
	if err := runSetup(t, root, run, p); err != nil {
		t.Fatalf("setup: %v", err)
	}
	sourceHash := projectSourceHash(t, p.dir)
	if err := runVmake(t, root, run, p.dir, "build", "--install"); err != nil {
		t.Fatalf("build: %v", err)
	}
	got := takeSnapshot(t, root, run, p)
	got.SourceTreeHash = sourceHash

	path := baselinePath(root, p)
	if shouldUpdate() {
		if err := saveBaseline(path, got); err != nil {
			t.Fatalf("save baseline: %v", err)
		}
		t.Logf("baseline updated: %s", path)
		return
	}

	want, err := loadBaseline(path)
	if err != nil {
		if os.IsNotExist(err) {
			t.Fatalf("no baseline at %s; run with -update to create", path)
		}
		t.Fatalf("load baseline: %v", err)
	}

	var diff strings.Builder
	if d := diffManifest(want.Manifest, got.Manifest); d != "" {
		fmt.Fprintln(&diff, d)
	}
	if d := diffFiles("install", want.InstallFiles, got.InstallFiles); d != "" {
		fmt.Fprintln(&diff, d)
	}
	if d := diffFiles("build", want.BuildFiles, got.BuildFiles); d != "" {
		fmt.Fprintln(&diff, d)
	}
	if want.SourceTreeHash != got.SourceTreeHash {
		fmt.Fprintf(&diff, "  source tree hash: want %s got %s\n", want.SourceTreeHash, got.SourceTreeHash)
	}

	if diff.Len() > 0 {
		t.Errorf("snapshot drift:\n%s", diff.String())
	}
}

func TestSnapshotsTestData(t *testing.T) {
	assertLiveVmakeUnchanged(t)
	root := projectRoot(t)
	projects := discoverProjects(t, filepath.Join(root, "test_data"))
	if len(projects) == 0 {
		t.Fatal("no projects discovered in test_data/")
	}
	for _, p := range projects {
		p := p
		t.Run(p.name, func(t *testing.T) {
			runSnapshot(t, root, p)
		})
	}
}

func TestSnapshotsTestLinux(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("firmware 17 needs GNU make 3.82+ and Linux package repos; run it on Linux")
	}
	assertLiveVmakeUnchanged(t)
	root := projectRoot(t)
	fw := filepath.Join(root, "test_linux", "17_firmware")
	if _, err := os.Stat(filepath.Join(fw, "build.go")); err != nil {
		t.Skip("test_linux/17_firmware not present")
	}
	p := project{name: "17_firmware", dir: fw}
	t.Run(p.name, func(t *testing.T) {
		runSnapshot(t, root, p)
	})
}
