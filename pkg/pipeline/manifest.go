package pipeline

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	exec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/internal/gitboundary"
	"github.com/spock2300/vmake/internal/jsonio"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/lockfile"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/repo"
	"github.com/spock2300/vmake/pkg/resolver"
	"github.com/spock2300/vmake/pkg/version"
)

type InstallManifestEntry struct {
	Name     string   `json:"name"`
	Version  string   `json:"version"`
	Source   string   `json:"source"`
	URL      string   `json:"url,omitempty"`
	Ref      string   `json:"ref,omitempty"`
	Path     string   `json:"path,omitempty"`
	Linked   bool     `json:"linked,omitempty"`
	LinkPath string   `json:"linkPath,omitempty"`
	Units    []string `json:"units,omitempty"`
}

func (e InstallManifestEntry) isPathModule() bool {
	return e.Source == resolver.SourceKindNative.String() && e.Version == resolver.LocalPathVersion && e.URL == "" && e.Path != ""
}

func (e InstallManifestEntry) pathModuleDir(root string) (string, os.FileInfo, error) {
	if e.Path == "" {
		return "", nil, fmt.Errorf("manifest path module %s has no recorded directory", e.Name)
	}
	dir := filepath.FromSlash(e.Path)
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(root, dir)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return "", nil, fmt.Errorf("manifest path module %s: %w", e.Name, err)
	}
	if !info.IsDir() {
		return "", nil, fmt.Errorf("manifest path module %s: %s is not a directory", e.Name, dir)
	}
	return dir, info, nil
}

type InstallManifestUnit struct {
	Name         string   `json:"name"`
	Install      bool     `json:"install"`
	Toolchain    string   `json:"toolchain"`
	Optimization string   `json:"optimization"`
	DebugInfo    bool     `json:"debugInfo"`
	Assertions   bool     `json:"assertions"`
	Roots        []string `json:"roots,omitempty"`
	DependsOn    []string `json:"dependsOn,omitempty"`
}

type InstallManifest struct {
	VMake        string                 `json:"vmake"`
	Toolchain    string                 `json:"toolchain,omitempty"`
	Optimization string                 `json:"optimization,omitempty"`
	DebugInfo    bool                   `json:"debugInfo,omitempty"`
	Assertions   bool                   `json:"assertions,omitempty"`
	Generated    string                 `json:"generated"`
	Units        []InstallManifestUnit  `json:"units,omitempty"`
	Packages     []InstallManifestEntry `json:"packages"`
}

func LoadInstallManifest(path string) (*InstallManifest, error) {
	var mf InstallManifest
	if err := jsonio.Load(path, &mf); err != nil {
		return nil, err
	}
	return &mf, nil
}

func WriteManifest(ctx *RuntimeContext, result *BuildResult, effectivePrefix string) error {
	base, err := ManifestProjectDir(ctx)
	if err != nil {
		return err
	}
	var packages []InstallManifestEntry
	gitCache := make(map[string]gitProvenance)
	recordedContainers := make(map[string]bool)
	builtPkgs := make(NeededSet)

	for _, name := range ctx.DepGraph.Order {
		node := ctx.DepGraph.Packages[name]
		if node == nil {
			continue
		}
		_, hasInstalledVer := result.InstalledVersions[name]
		if result.PkgDirs[name] != nil || hasInstalledVer {
			builtPkgs[name] = true
		}
		if node.IsLocal() {
			dirs := result.PkgDirs[name]
			if dirs == nil {
				continue
			}
			sourceDir := dirs.RecipeDir
			relPath, err := filepath.Rel(base, sourceDir)
			if err != nil {
				return fmt.Errorf("manifest path for %s: %w", name, err)
			}
			if relPath == ".." || strings.HasPrefix(relPath, ".."+string(filepath.Separator)) {
				return fmt.Errorf("local package %s source %q is outside project root %q", name, sourceDir, base)
			}
			entry := InstallManifestEntry{
				Name:   name,
				Source: resolver.SourceKindLocal.String(),
				URL:    firstGitURL(node),
				Path:   filepath.ToSlash(relPath),
			}
			if !applyManifestLocalSourceLink(&entry, node, true) {
				srcDir := sourceDir
				if node.HasOwnGit() {
					srcDir = packageSourceTree(ctx, name, node)
					if bctx := result.BuildCtxs[name]; bctx != nil && bctx.SourceDir() != "" {
						srcDir = bctx.SourceDir()
					}
				}
				prov, err := resolveGitProvenance(ctx.Context, srcDir, base, node.HasOwnGit(), gitCache)
				if err != nil {
					return fmt.Errorf("manifest provenance for %s: %w", name, err)
				}
				entry.Version, entry.Ref = prov.version, prov.ref
			}
			packages = append(packages, entry)
			continue
		}

		// Record native container once when any of its packages participated in the build.
		if node.IsNative() {
			if result.PkgDirs[name] == nil && !hasInstalledVer {
				continue
			}
			cID := node.Container
			if cID != "" && !recordedContainers[cID] {
				recordedContainers[cID] = true
				if c := ctx.DepGraph.Containers[cID]; c != nil {
					packages = append(packages, manifestEntryForContainer(base, c))
				}
			}
			// If this native member also has its own SetGit source, record it orthogonally.
			if node.HasOwnGit() {
				entry := InstallManifestEntry{
					Name:   name,
					Source: "git",
					URL:    firstGitURL(node),
				}
				if !applyManifestLocalSourceLink(&entry, node, true) {
					if locked, ok := ctx.Lock.GetSource(name); ok && locked != nil {
						entry.Version = locked.Version
						entry.Ref = locked.Commit
						if ref, ok := api.BindPackageVersions(node.Pkg)[locked.Version]; ok && ref != "" {
							entry.Ref = ref
						}
					} else if bctx := result.BuildCtxs[name]; bctx != nil && bctx.SourceDir() != "" {
						prov, err := resolveGitProvenance(ctx.Context, bctx.SourceDir(), base, true, gitCache)
						if err != nil {
							return fmt.Errorf("manifest provenance for %s: %w", name, err)
						}
						entry.Version, entry.Ref = prov.version, prov.ref
					}
				}
				packages = append(packages, entry)
			}
			continue
		}

		// Registry package.
		ver, ok := result.InstalledVersions[name]
		if !ok {
			continue
		}
		entry := InstallManifestEntry{
			Name:    name,
			Version: ver,
			Source:  resolver.SourceKindRegistry.String(),
			URL:     firstGitURL(node),
		}
		if !applyManifestLocalSourceLink(&entry, node, false) && node.Pkg != nil {
			if ref, ok := api.BindPackageVersions(node.Pkg)[ver]; ok {
				entry.Ref = ref
			}
		}
		packages = append(packages, entry)
	}
	neededContainers := NeededContainers(ctx.DepGraph, builtPkgs)
	for _, cID := range slices.Sorted(maps.Keys(neededContainers)) {
		if recordedContainers[cID] {
			continue
		}
		c := ctx.DepGraph.Containers[cID]
		if c == nil || c.IsLocal() {
			continue
		}
		recordedContainers[cID] = true
		packages = append(packages, manifestEntryForContainer(base, c))
	}
	if result.MultiUnit {
		unitsByPkg := make(map[string]map[string]bool)
		for _, f := range result.InstallFiles {
			if f.Package == "" {
				continue
			}
			if unitsByPkg[f.Package] == nil {
				unitsByPkg[f.Package] = make(map[string]bool)
			}
			for _, unit := range f.Units {
				unitsByPkg[f.Package][unit] = true
			}
			if f.Unit != "" {
				unitsByPkg[f.Package][f.Unit] = true
			}
		}
		for i := range packages {
			if names := unitsByPkg[packages[i].Name]; len(names) > 0 {
				packages[i].Units = slices.Sorted(maps.Keys(names))
			}
		}
	}
	mf := InstallManifest{
		VMake:     version.Version,
		Generated: time.Now().UTC().Format(time.RFC3339),
		Packages:  packages,
	}
	if result.MultiUnit {
		mf.Units = make([]InstallManifestUnit, 0, len(result.Units))
		for _, u := range result.Units {
			mf.Units = append(mf.Units, InstallManifestUnit{
				Name:         u.Name,
				Install:      u.Install,
				Toolchain:    u.TcName,
				Optimization: u.Axes.Optimization,
				DebugInfo:    u.Axes.DebugInfo,
				Assertions:   u.Axes.Assertions,
				Roots:        append([]string(nil), u.Roots...),
				DependsOn:    append([]string(nil), u.DependsOn...),
			})
		}
	} else {
		mf.Toolchain = result.TcName
		mf.Optimization = result.Axes.Optimization
		mf.DebugInfo = result.Axes.DebugInfo
		mf.Assertions = result.Axes.Assertions
	}
	if err := checkInstallMetadata(effectivePrefix, result.InstallFiles); err != nil {
		return err
	}
	return jsonio.Save(filepath.Join(effectivePrefix, installManifestName), mf)
}

const installManifestName = "manifest.json"

func checkInstallMetadata(prefix string, files []build.InstalledFile) error {
	check, err := installMetadataGuard(prefix)
	if err != nil {
		return err
	}
	for _, file := range files {
		if err := check(file.Destination); err != nil {
			return err
		}
	}
	return nil
}

func installMetadataGuard(prefix string) (func(string) error, error) {
	var paths []string
	var existing []os.FileInfo
	for _, name := range []string{installManifestName, jsonio.TempPath(installManifestName), InstallOwnershipMarker, InstallOwnershipMarker + ".tmp"} {
		path, err := fs.ResolveInstallDestination(prefix, name)
		if err != nil {
			return nil, err
		}
		paths = append(paths, path)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("install path %q is reserved for VMake metadata and must be a regular file; use another subdirectory", path)
		}
		existing = append(existing, info)
	}
	return func(dest string) error {
		for _, path := range paths {
			if fs.WithinDir(path, dest) {
				return fmt.Errorf("cannot write manifest: install destination %q is reserved for VMake metadata; use a subdirectory", dest)
			}
		}
		if len(existing) == 0 {
			return nil
		}
		info, err := os.Stat(dest)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, reserved := range existing {
			if os.SameFile(reserved, info) {
				return fmt.Errorf("install destination %q aliases reserved VMake metadata %q; use another file", dest, reserved.Name())
			}
		}
		return nil
	}, nil
}

func firstGitURL(node *resolver.PackageNode) string {
	if node != nil && node.Pkg != nil {
		if urls := api.BindPackageGitURLs(node.Pkg); len(urls) > 0 {
			return urls[0]
		}
	}
	return ""
}

func applyManifestLocalSourceLink(entry *InstallManifestEntry, node *resolver.PackageNode, setVersion bool) bool {
	if !isLocalSourceLink(node) {
		return false
	}
	entry.Linked = true
	entry.LinkPath = node.Source.Link.Path
	entry.Ref = node.Source.Link.Commit
	if setVersion {
		entry.Version = resolver.LocalLinkVersion
	}
	return true
}

func formatManifestRef(ref string) string {
	short := repo.ShortCommit(ref)
	if short != ref {
		return short + "..."
	}
	return short
}

func manifestEntryForContainer(base string, c *resolver.ContainerNode) InstallManifestEntry {
	entry := InstallManifestEntry{
		Name:    c.ID,
		Version: c.Version,
		Source:  c.Kind.String(),
		URL:     c.URL,
	}
	if c.IsLinked() {
		entry.Version = resolver.LocalLinkVersion
		entry.Linked = true
		entry.LinkPath = c.Link.Path
		entry.Ref = c.Link.Commit
	} else if c.IsLocalPath() {
		entry.Version = c.Version
		entry.Ref = c.Commit
		if rel, err := filepath.Rel(base, c.Dir); err == nil {
			entry.Path = filepath.ToSlash(rel)
		} else {
			entry.Path = c.Dir
		}
	} else {
		if ref, ok := c.Versions[c.Version]; ok && ref != "" {
			entry.Ref = ref
		} else if c.Commit != "" {
			entry.Ref = c.Commit
		}
	}
	return entry
}

// ImportManifestIntoLock pins remote container and SetGit source versions from
// an install manifest into vmake.lock v2 BEFORE dependency resolution, so the
// graph is built from the pinned versions (not from latest-matching tags).
func ImportManifestIntoLock(ctx context.Context, projectDir, lockPath string, mf *InstallManifest) error {
	l, err := lockfile.LoadOrCreate(lockPath)
	if err != nil {
		return err
	}
	local, err := config.LoadLocal(projectDir)
	if err != nil {
		return err
	}
	changed := false
	for _, entry := range mf.Packages {
		switch entry.Source {
		case "native", "registry", "git", "local":
			if entry.Linked || entry.isPathModule() || (entry.Source == "local" && (entry.URL == "" || entry.Ref == "unknown")) {
				continue
			}
			if _, linked := local.Links[entry.Name]; linked {
				vlog.Info("  skip manifest entry %s (linked)", entry.Name)
				continue
			}
			ref := entry.Ref
			if ref == "" {
				ref = entry.Version
			}
			if ref == "" {
				vlog.Info("  skip manifest entry %s (empty ref)", entry.Name)
				continue
			}
			ver := entry.Version
			if ver == "" && !repo.IsCommitID(ref) {
				ver = ref
			}
			if entry.URL == "" {
				return fmt.Errorf("manifest entry %s has no URL; cannot resolve commit for %s", entry.Name, ref)
			}
			vlog.Info("  %s: resolving %s from %s", entry.Name, ref, repo.RedactURL(entry.URL))
			commit, err := repo.ResolveRemoteCommitContext(ctx, entry.URL, ref)
			if err != nil {
				return fmt.Errorf("resolve commit for %s@%s: %w", entry.Name, ref, err)
			}
			if entry.Source == "native" {
				l.SetContainer(entry.Name, &lockfile.LockedContainer{
					Version: ver,
					Commit:  commit,
					Source:  "native",
				})
			} else {
				l.SetSource(entry.Name, &lockfile.LockedSource{
					Version: ver,
					Commit:  commit,
					URL:     entry.URL,
				})
			}
			vlog.Info("  pin %s -> %s (%s, commit %s)", entry.Name, lockfile.DisplayVersion(ver, commit), entry.Source, repo.ShortCommit(commit))
			changed = true
		}
	}
	if changed {
		return l.Save(lockPath)
	}
	return nil
}

// CheckoutManifestLocals checks out local packages to the refs recorded in an
// install manifest. Local packages with a managed git source are skipped: the
// manifest ref belongs to the upstream clone, while the checkout would run
// against the project repository, and the build materializes the recorded
// source version on its own.
func CheckoutManifestLocals(ctx *RuntimeContext, mf *InstallManifest) error {
	base, err := ManifestProjectDir(ctx)
	if err != nil {
		return err
	}

	for _, entry := range mf.Packages {
		if entry.Linked {
			continue
		}
		if entry.isPathModule() {
			container := ctx.DepGraph.Containers[entry.Name]
			if container != nil && container.IsLinked() {
				continue
			}
			if !container.IsLocalPath() {
				return fmt.Errorf("manifest path module %s is not a path module in the project graph", entry.Name)
			}
			_, recorded, err := entry.pathModuleDir(base)
			if err != nil {
				return err
			}
			selected, err := os.Stat(container.Dir)
			if err != nil {
				return err
			}
			if !os.SameFile(recorded, selected) {
				return fmt.Errorf("manifest path %q does not match module %s directory %q", entry.Path, entry.Name, container.Dir)
			}
			continue
		}
		if entry.Source != "local" {
			continue
		}
		if entry.Ref == "" || entry.Ref == "unknown" {
			continue
		}
		target, err := ResolveManifestEntryPath(base, entry.Path)
		if err != nil {
			return err
		}
		node := localManifestNode(ctx, entry.Name)
		if node == nil {
			return fmt.Errorf("manifest local package %q not found in the project graph", entry.Name)
		}
		if !node.IsLocal() {
			return fmt.Errorf("manifest package %q is not a local package", entry.Name)
		}
		if len(api.BindPackageGitURLs(node.Pkg)) > 0 {
			vlog.Info("  skip checkout %s (managed git source)", entry.Name)
			continue
		}
		if node.Source == nil {
			return fmt.Errorf("manifest local package %q has no source directory", entry.Name)
		}
		sourceDir, err := filepath.Abs(node.Source.Dir)
		if err != nil {
			return fmt.Errorf("resolve manifest source for %s: %w", entry.Name, err)
		}
		if target != CanonicalInstallPath(sourceDir) {
			return fmt.Errorf("manifest path %q does not match local package %q source directory", entry.Path, entry.Name)
		}
		if err := repo.CheckoutProjectWorktree(ctx.Context, target, entry.Ref, base); err != nil {
			return fmt.Errorf("checkout %s: %w", entry.Name, err)
		}
		vlog.Info("  checkout %s -> %s", entry.Name, formatManifestRef(entry.Ref))
	}
	return nil
}

func CheckoutManifest(
	projectDir, depsDir string,
	sourceMgr *repo.SourceManager,
	newPkgRef func(repoName, pkgName string) *api.Package,
	mf *InstallManifest,
	filterName string,
) error {
	var store *repo.SourceStore
	if sourceMgr != nil {
		store = repo.NewSourceStoreFromManager(sourceMgr)
	} else if depsDir != "" {
		store = repo.NewSourceStore(depsDir, "")
	}
	found := false
	var failures []error
	for _, entry := range mf.Packages {
		if filterName != "" && entry.Name != filterName {
			continue
		}
		found = true
		if entry.Linked {
			vlog.Info("  SKIP %s (linked to %s; run 'vmake pkg unlink %s' first)", entry.Name, entry.LinkPath, entry.Name)
			continue
		}

		if entry.isPathModule() {
			dir, _, err := entry.pathModuleDir(projectDir)
			if err != nil {
				failures = append(failures, err)
			} else {
				vlog.Info("  SKIP %s (local path module at %s)", entry.Name, dir)
			}
			continue
		}
		switch entry.Source {
		case "local":
			if err := CheckoutManifestLocalEntry(projectDir, sourceMgr, entry); err != nil {
				return errors.Join(append(failures, err)...)
			}
		case "native", "registry", "git":
			if err := CheckoutManifestRemoteEntry(projectDir, depsDir, store, newPkgRef, entry); err != nil {
				failures = append(failures, fmt.Errorf("checkout %s: %w", entry.Name, err))
			}
		default:
			vlog.Info("  SKIP %s (unknown source: %s)", entry.Name, entry.Source)
		}
	}
	if filterName != "" && !found {
		return fmt.Errorf("Package '%s' not found in manifest", filterName)
	}
	return errors.Join(failures...)
}

func CheckoutManifestRemoteEntry(
	projectDir, depsDir string,
	store *repo.SourceStore,
	newPkgRef func(repoName, pkgName string) *api.Package,
	entry InstallManifestEntry,
) error {
	if entry.Ref == "" {
		vlog.Info("  SKIP %s (no ref recorded)", entry.Name)
		return nil
	}
	if store == nil {
		return errors.New("source manager unavailable")
	}
	repoName, pkgName, ok := api.SplitPackageRef(entry.Name)
	if !ok {
		return fmt.Errorf("invalid package reference %q", entry.Name)
	}
	var urls []string
	if newPkgRef != nil {
		pkg := newPkgRef(repoName, pkgName)
		if entry.URL != "" {
			pkg.SetGit(entry.URL)
		}
		urls = api.BindPackageGitURLs(pkg)
	} else if entry.URL != "" {
		urls = []string{entry.URL}
	}
	key, err := resolveDiskSourceKey(projectDir, depsDir, entry.Name)
	if err != nil {
		return err
	}
	if entry.Source == "git" {
		key = repo.NativeMemberSourceKey(key)
	}
	if _, err := store.Materialize(repo.SourceSpec{
		Kind: repo.SourceSpecGit,
		Key:  key,
		URLs: urls,
		Ref:  entry.Ref,
	}); err != nil {
		return err
	}
	vlog.Info("  OK   %s -> %s", entry.Name, entry.Ref)
	return nil
}

func CheckoutManifestLocalEntry(projectDir string, sourceMgr *repo.SourceManager, entry InstallManifestEntry) error {
	if entry.Linked || entry.isPathModule() {
		return nil
	}
	if entry.Ref == "" || entry.Ref == "unknown" {
		vlog.Info("  SKIP %s (no ref recorded)", entry.Name)
		return nil
	}
	sourceDir, err := ResolveManifestEntryPath(projectDir, entry.Path)
	if err != nil {
		return fmt.Errorf("checkout %s: %w", entry.Name, err)
	}
	if !fs.FileExists(sourceDir) {
		vlog.Info("  SKIP %s (path not found: %s)", entry.Name, entry.Path)
		return nil
	}
	scriptPath := filepath.Join(sourceDir, "build.go")
	if !fs.FileExists(scriptPath) {
		return fmt.Errorf("checkout %s: %s is not a package directory (build.go not found)", entry.Name, entry.Path)
	}

	ref := formatManifestRef(entry.Ref)

	urls, submodules, err := detectLocalManagedGit(projectDir, entry.Name, sourceDir, scriptPath)
	if err != nil {
		return fmt.Errorf("checkout %s at %s: %w", entry.Name, ref, err)
	}
	if len(urls) > 0 {
		if sourceMgr == nil {
			vlog.Info("  SKIP %s (managed git source)", entry.Name)
			return nil
		}
		store := repo.NewSourceStoreFromManager(sourceMgr)
		if _, err := store.Materialize(repo.SourceSpec{
			Kind:       repo.SourceSpecGit,
			Key:        entry.Name,
			URLs:       urls,
			Ref:        entry.Ref,
			Submodules: submodules,
		}); err != nil {
			return fmt.Errorf("checkout %s at %s: %w", entry.Name, ref, err)
		}
		vlog.Info("  OK   %s -> %s", entry.Name, ref)
		return nil
	}

	if err := repo.CheckoutProjectWorktree(context.Background(), sourceDir, entry.Ref, projectDir); err != nil {
		return fmt.Errorf("checkout %s at %s: %w", entry.Name, ref, err)
	}
	vlog.Info("  OK   %s -> %s", entry.Name, ref)
	return nil
}

func detectLocalManagedGit(projectDir, name, sourceDir, scriptPath string) ([]string, bool, error) {
	root, err := fs.CanonicalPath(projectDir)
	if err != nil {
		return nil, false, fmt.Errorf("resolve manifest project root: %w", err)
	}
	opts, err := buildscript.DetectScriptOptions(sourceDir, root)
	if err != nil {
		return nil, false, fmt.Errorf("script options: %w", err)
	}
	src := *buildscript.NewSource(name, scriptPath, sourceDir, false)
	src.Script = opts
	pkg, err := buildscript.LoadBuildScript(&src, nil)
	if err != nil {
		if errors.Is(err, buildscript.ErrNoEntryPoint) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("load build.go: %w", err)
	}
	if pkg == nil {
		return nil, false, fmt.Errorf("load build.go: empty package")
	}
	return api.BindPackageGitURLs(pkg), api.BindPackageSubmodules(pkg), nil
}

func ManifestProjectDir(ctx *RuntimeContext) (string, error) {
	if ctx != nil && ctx.Paths != nil && ctx.Paths.ProjectDir != "" {
		return fs.CanonicalPath(ctx.Paths.ProjectDir)
	}
	if ctx != nil && ctx.WorkDir != "" {
		return fs.CanonicalPath(ctx.WorkDir)
	}
	return "", errors.New("manifest requires an explicit project root")
}

// ResolveManifestEntryPath resolves a manifest path against the project root
// and rejects paths that escape it. A path may contain ".." as long as the
// resolved location remains inside the project.
func ResolveManifestEntryPath(projectDir, entryPath string) (string, error) {
	if projectDir == "" {
		return "", errors.New("manifest requires an explicit project root")
	}
	if strings.TrimSpace(entryPath) == "" {
		return "", fmt.Errorf("manifest path is empty")
	}
	if filepath.IsAbs(entryPath) {
		return "", fmt.Errorf("manifest path %q must be relative to the project root", entryPath)
	}
	if filepath.VolumeName(entryPath) != "" {
		return "", fmt.Errorf("manifest path %q must not contain a volume", entryPath)
	}
	absolute, err := filepath.Abs(projectDir)
	if err != nil {
		return "", fmt.Errorf("resolve project root %q: %w", projectDir, err)
	}
	base := CanonicalInstallPath(absolute)
	target := CanonicalInstallPath(filepath.Join(absolute, entryPath))
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("manifest path %q escapes the project root", entryPath)
	}
	return target, nil
}

func localManifestNode(ctx *RuntimeContext, name string) *resolver.PackageNode {
	if ctx == nil || ctx.DepGraph == nil {
		return nil
	}
	node := ctx.DepGraph.Packages[name]
	if node == nil || node.Pkg == nil {
		return nil
	}
	return node
}

type gitProvenance struct {
	version string
	ref     string
}

func resolveGitProvenance(ctx context.Context, dir, projectRoot string, managed bool, cache map[string]gitProvenance) (gitProvenance, error) {
	unknown := gitProvenance{version: "unknown", ref: "unknown"}
	if managed {
		root, err := fs.CanonicalPath(dir)
		if err != nil || !fs.WithinDir(projectRoot, root) {
			return unknown, nil
		}
		projectRoot = root
	}
	top, ok, err := gitboundary.GitProjectTopLevel(ctx, dir, projectRoot)
	if err != nil || !ok {
		return unknown, err
	}
	if cached, ok := cache[top]; ok {
		return cached, nil
	}
	ref, ok, err := gitboundary.Head(ctx, top)
	if err != nil || !ok {
		return unknown, err
	}
	out, err := gitboundary.Run([]string{"describe", "--tags", "--always", "--dirty"}, exec.RunOptions{Context: ctx, Dir: top, Quiet: true})
	if err != nil {
		return unknown, err
	}
	res := gitProvenance{version: exec.TrimOutput(out), ref: ref}
	cache[top] = res
	return res, nil
}
