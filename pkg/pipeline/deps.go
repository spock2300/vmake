package pipeline

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"slices"

	"github.com/spock2300/vmake/internal/scriptcall"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/lockfile"
	"github.com/spock2300/vmake/pkg/repo"
	"github.com/spock2300/vmake/pkg/resolver"
)

type DepsUpdateResult struct {
	Lock    *lockfile.Lock    `json:"lock"`
	Changes []lockfile.Change `json:"changes"`
	DryRun  bool              `json:"dryRun"`
}

type DepsSyncOptions struct {
	DryRun bool
	Prune  bool
}

func SyncOrUpdateDeps(ctx *RuntimeContext, dryRun bool) (*DepsUpdateResult, error) {
	return SyncOrUpdateDepsWithOptions(ctx, DepsSyncOptions{DryRun: dryRun})
}

func resolveProjectNeeded(ctx *RuntimeContext, logFilter, seal bool) (NeededSet, error) {
	if ctx != nil && ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit {
		resolved, unitsByName, _, err := ctx.Workspace().prepareUnitContexts(EvaluateOptions{
			Resolved: ctx.ResolvedConfig,
		})
		if err != nil {
			return nil, err
		}
		union := make(NeededSet)
		for _, uName := range resolved.UnitOrder {
			uCtx := unitsByName[uName]
			if err := ApplyConfigured(uCtx); err != nil {
				return nil, fmt.Errorf("unit %q: %w", uName, err)
			}
			uNeeded, err := resolveNeeded(uCtx, false, false)
			if err != nil {
				return nil, fmt.Errorf("unit %q: %w", uName, err)
			}
			uSrcNeeded, err := resolveSourceNeeded(uCtx, uNeeded)
			if err != nil {
				return nil, fmt.Errorf("unit %q: %w", uName, err)
			}
			for pkg := range uNeeded {
				union[pkg] = true
			}
			for pkg := range uSrcNeeded {
				union[pkg] = true
			}
		}
		return union, nil
	}
	needed, err := resolveNeeded(ctx, logFilter, seal)
	if err != nil {
		return nil, err
	}
	srcNeeded, err := resolveSourceNeeded(ctx, needed)
	if err != nil {
		return nil, err
	}
	return unionNeededSets(needed, srcNeeded), nil
}

func SyncOrUpdateDepsWithOptions(ctx *RuntimeContext, opts DepsSyncOptions) (_ *DepsUpdateResult, err error) {
	defer scriptcall.Recover(&err)
	dryRun := opts.DryRun
	needed, err := resolveProjectNeeded(ctx, true, true)
	if err != nil {
		return nil, err
	}
	containerQuery := ctx.lockQuery().Containers()
	sourceQuery := ctx.lockQuery().Sources()
	for cID := range ctx.DepGraph.Containers {
		if containerQuery.NeedsSync(cID) {
			for pkgName, node := range ctx.DepGraph.Packages {
				if node != nil && (node.Container == cID || slices.Contains(node.ScriptContainers, cID)) {
					needed[pkgName] = true
				}
			}
		}
	}
	for name := range ctx.DepGraph.Packages {
		if sourceQuery.NeedsSync(name) {
			needed[name] = true
		}
	}
	rc := newRunContext(ctx, BuildOptions{}, nil)
	conf, err := prepareConfig(rc, needed, nil)
	if err != nil {
		return nil, err
	}

	src := newSourceStage(rc, conf)
	src.pruneLock = opts.Prune
	if dryRun {
		tmpDir, err := os.MkdirTemp("", "vmake-deps-dryrun-*")
		if err != nil {
			return nil, fmt.Errorf("create dry-run temp dir: %w", err)
		}
		defer os.RemoveAll(tmpDir)
		src.dryRun = true
		src.dryRunDepsDir = tmpDir
	}
	if err := src.prepareAllPackages(); err != nil {
		return nil, err
	}
	if !dryRun {
		if err := src.applyPatchesToNeeded(); err != nil {
			return nil, err
		}
	}
	updated, err := src.buildLockfile()
	if err != nil {
		return nil, err
	}
	changes := lockfile.Diff(ctx.Lock, updated)
	if changes == nil {
		changes = []lockfile.Change{}
	}
	if !dryRun {
		if err := src.saveLockfile(updated); err != nil {
			return nil, err
		}
	}
	return &DepsUpdateResult{
		Lock:    updated,
		Changes: changes,
		DryRun:  dryRun,
	}, nil
}

type DepPackageStatus struct {
	Section      string   `json:"section,omitempty"`
	Name         string   `json:"name"`
	Source       string   `json:"source"`
	Version      string   `json:"version"`
	Commit       string   `json:"commit"`
	Constraints  []string `json:"constraints"`
	Usages       []string `json:"usages,omitempty"`
	Pinned       string   `json:"pinned,omitempty"`
	Linked       string   `json:"linked,omitempty"`
	Dirty        bool     `json:"dirty"`
	Materialized bool     `json:"materialized"`
	Cached       bool     `json:"cached"`
	State        string   `json:"state"`
}

type DepsStatusReport struct {
	LockPath         string             `json:"lockPath"`
	LockExists       bool               `json:"lockExists"`
	Packages         []DepPackageStatus `json:"packages"`
	StaleLockEntries []string           `json:"staleLockEntries,omitempty"`
}

func InspectDepsStatus(ctx *RuntimeContext) (_ *DepsStatusReport, err error) {
	defer scriptcall.Recover(&err)
	needed, err := resolveProjectNeeded(ctx, true, true)
	if err != nil {
		return nil, err
	}
	_, statErr := os.Stat(ctx.LockPath)
	lockExists := statErr == nil
	store := ctx.sourceStore()
	neededContainers := NeededContainers(ctx.DepGraph, needed)
	usagesByContainer := containerUsages(ctx.DepGraph, needed)

	seenContainers := make(map[string]bool)
	seenSources := make(map[string]bool)
	var packages []DepPackageStatus

	// 1. External containers (native & registry).
	for _, id := range slices.Sorted(maps.Keys(ctx.DepGraph.Containers)) {
		c := ctx.DepGraph.Containers[id]
		if c == nil || c.IsLocal() {
			continue
		}
		seenContainers[id] = true
		if !neededContainers[id] {
			continue
		}
		constraints := append([]string{}, c.Constraints...)
		pinned := ctx.Pins[id]
		linked := ctx.SourceLinks[id]
		if c.IsLocalPath() {
			packages = append(packages, DepPackageStatus{
				Section:      string(resolver.LockSectionContainer),
				Name:         id,
				Source:       "path",
				Version:      c.Version,
				Commit:       c.Commit,
				Constraints:  constraints,
				Usages:       usagesByContainer[id],
				Linked:       c.Dir,
				Dirty:        repo.IsDirtyContext(ctx.Context, c.Dir),
				Materialized: true,
				State:        "path",
			})
			continue
		}
		if linked != "" {
			commit := c.Commit
			if c.Link != nil && c.Link.Commit != "" {
				commit = c.Link.Commit
			}
			packages = append(packages, linkedDepStatus(ctx, depStatusInput{
				section: resolver.LockSectionContainer, name: id, source: c.Kind.String(),
				commit: commit, constraints: constraints, usages: usagesByContainer[id],
				pinned: pinned, linked: linked,
			}))
			continue
		}

		var locked *lockfile.LockedContainer
		hasLock := false
		if ctx.Lock != nil {
			locked, hasLock = ctx.Lock.GetContainer(id)
		}

		if c.IsRegistry() {
			head := c.Commit
			if head == "" && ctx.Paths != nil && ctx.Paths.ReposDir != "" {
				mgr := repo.NewRepoManager(ctx.Paths.ReposDir)
				if mgr.Exists(c.Repo) {
					head, _ = repo.GetCurrentCommitContext(ctx.Context, mgr.Path(c.Repo))
				}
			}
			commit := head
			if hasLock && locked.Commit != "" {
				commit = locked.Commit
			}
			state := "locked"
			if !hasLock {
				state = "unlocked"
			} else if locked.Commit != "" && head != "" && head != locked.Commit {
				state = "wrapper_outdated"
			}
			packages = append(packages, DepPackageStatus{
				Section:      string(resolver.LockSectionContainer),
				Name:         id,
				Source:       c.Kind.String(),
				Commit:       commit,
				Constraints:  constraints,
				Usages:       usagesByContainer[id],
				Materialized: true,
				State:        state,
			})
			continue
		}

		var urls []string
		if c.URL != "" {
			urls = []string{c.URL}
		}
		packages = append(packages, inspectGitDepStatus(ctx, store, depStatusInput{
			section: resolver.LockSectionContainer, name: id, source: c.Kind.String(), treeKey: id,
			nativeVersion: c.Version, nativeCommit: c.Commit, urls: urls,
			constraints: constraints, usages: usagesByContainer[id], pinned: pinned, hasLock: hasLock,
		}))
	}

	// 2. Independent SetGit sources (local, registry, native members).
	for _, name := range ctx.Resolver.GetOrder() {
		node := ctx.DepGraph.Packages[name]
		if node == nil || !node.HasOwnGit() {
			continue
		}
		seenSources[name] = true
		if !needed[name] {
			continue
		}

		constraints := append([]string{}, node.Constraints...)
		pinned := ctx.Pins[name]
		spec := packageSourceSpec(ctx, name, node)
		if spec.Kind == repo.SourceSpecInPlace && node.Source != nil && node.Source.Link != nil {
			packages = append(packages, linkedDepStatus(ctx, depStatusInput{
				section: resolver.LockSectionSource, name: name, source: "git",
				commit: node.Source.Link.Commit, constraints: constraints,
				pinned: pinned, linked: spec.InPlace,
			}))
			continue
		}

		hasLock := false
		if ctx.Lock != nil {
			_, hasLock = ctx.Lock.GetSource(name)
		}
		selected := ""
		if len(api.BindPackageVersions(node.Pkg)) > 0 {
			_, semver, _ := resolver.SplitConstraints(name, node.Constraints)
			if len(semver) > 0 {
				selected, _ = api.BindPackageSelectVersionMulti(node.Pkg, semver)
			} else {
				selected, _ = api.BindPackageSelectVersion(node.Pkg, "")
			}
		}
		packages = append(packages, inspectGitDepStatus(ctx, store, depStatusInput{
			section: resolver.LockSectionSource, name: name, source: "git", treeKey: spec.Key,
			nativeVersion: selected, urls: api.BindPackageGitURLs(node.Pkg),
			constraints: constraints, pinned: pinned, hasLock: hasLock,
		}))
	}

	var stale []string
	if ctx.Lock != nil {
		appendStale := func(names []string, seen map[string]bool) {
			for _, name := range names {
				if !seen[name] && ctx.SourceLinks[name] == "" {
					stale = append(stale, name)
				}
			}
		}
		appendStale(ctx.Lock.SortedContainerNames(), seenContainers)
		appendStale(ctx.Lock.SortedSourceNames(), seenSources)
	}
	if packages == nil {
		packages = []DepPackageStatus{}
	}
	return &DepsStatusReport{
		LockPath:         ctx.LockPath,
		LockExists:       lockExists,
		Packages:         packages,
		StaleLockEntries: stale,
	}, nil
}

type depStatusInput struct {
	section       resolver.LockSection
	name          string
	treeKey       string
	source        string
	commit        string
	nativeVersion string
	nativeCommit  string
	urls          []string
	constraints   []string
	usages        []string
	pinned        string
	linked        string
	hasLock       bool
}

func linkedDepStatus(ctx *RuntimeContext, in depStatusInput) DepPackageStatus {
	return DepPackageStatus{
		Section:      string(in.section),
		Name:         in.name,
		Source:       in.source,
		Version:      resolver.LocalLinkVersion,
		Commit:       in.commit,
		Constraints:  in.constraints,
		Usages:       in.usages,
		Pinned:       in.pinned,
		Linked:       in.linked,
		Dirty:        repo.IsDirtyContext(ctx.Context, in.linked),
		Materialized: true,
		State:        "linked",
	}
}

func inspectGitDepStatus(ctx *RuntimeContext, store *repo.SourceStore, in depStatusInput) DepPackageStatus {
	query := resolver.LockQuery{Pins: ctx.Pins, Lock: ctx.Lock, Section: in.section}
	decision := query.Decide(in.name, in.nativeVersion, in.nativeCommit)
	version, commit := decision.Version, decision.Commit
	if decision.Provenance == resolver.ProvenanceTargetCommit {
		version = ""
	}
	pinMismatch := false
	if problem, ok := query.PinLockMismatch(in.name); ok {
		pinMismatch = problem.Pin != ""
	}

	treeCommit := store.CommitFor(in.treeKey)
	materialized := false
	if commit != "" {
		materialized = treeCommit != "" && treeCommit == commit
	} else if !pinMismatch && treeCommit != "" && version == "" {
		commit = treeCommit
		materialized = true
	}
	dirty := materialized && repo.IsDirtyContext(ctx.Context, store.SourceDir(in.treeKey))
	cached := store.Manager().HasCachedCommit(in.urls, commit)

	state := "locked"
	switch {
	case !in.hasLock:
		state = "unlocked"
	case pinMismatch:
		state = "pin_mismatch"
	case !materialized:
		state = "missing"
	case in.pinned != "":
		state = "pinned"
	}
	return DepPackageStatus{
		Section:      string(in.section),
		Name:         in.name,
		Source:       in.source,
		Version:      version,
		Commit:       commit,
		Constraints:  in.constraints,
		Usages:       in.usages,
		Pinned:       in.pinned,
		Dirty:        dirty,
		Materialized: materialized,
		Cached:       cached,
		State:        state,
	}
}

type FetchedPackage struct {
	Section string `json:"section,omitempty"`
	Name    string `json:"name"`
	Version string `json:"version"`
	Commit  string `json:"commit"`
	SrcDir  string `json:"srcDir"`
}

type DepsFetchResult struct {
	Packages []FetchedPackage `json:"packages"`
}

// FetchDeps materializes locked dependency containers and SetGit sources into
// the project tree.
func FetchDeps(ctx *RuntimeContext, pkgs []string, all bool, offline bool, onFetched func([]FetchedPackage)) (_ *DepsFetchResult, err error) {
	defer scriptcall.Recover(&err)
	var needed NeededSet
	if all {
		needed = make(map[string]bool, len(ctx.DepGraph.Packages))
		for name := range ctx.DepGraph.Packages {
			needed[name] = true
		}
	} else {
		needed, err = resolveProjectNeeded(ctx, true, true)
		if err != nil {
			return nil, err
		}
	}
	if len(pkgs) > 0 {
		selected := make(map[string]bool)
		for _, want := range pkgs {
			if node := ctx.DepGraph.Packages[want]; node != nil {
				selected[want] = true
				continue
			}
			if c := ctx.DepGraph.Containers[want]; c != nil {
				matched := false
				for name, node := range ctx.DepGraph.Packages {
					if node != nil && (node.Container == want || slices.Contains(node.ScriptContainers, want)) && needed[name] {
						selected[name] = true
						matched = true
					}
				}
				if !matched {
					for name, node := range ctx.DepGraph.Packages {
						if node != nil && (node.Container == want || slices.Contains(node.ScriptContainers, want)) {
							selected[name] = true
							matched = true
						}
					}
				}
				if matched {
					continue
				}
			}
			return nil, fmt.Errorf("package or container %q is not in the dependency graph", want)
		}
		needed = selected
	}

	rc := newRunContext(ctx, BuildOptions{}, nil)
	conf, err := prepareConfig(rc, needed, nil)
	if err != nil {
		return nil, err
	}
	src := newSourceStage(rc, conf)
	src.offline = offline
	src.locked = true
	if err := src.prepareAllPackages(); err != nil {
		return nil, err
	}

	var fetched []FetchedPackage
	neededContainers := NeededContainers(ctx.DepGraph, needed)
	for _, id := range slices.Sorted(maps.Keys(neededContainers)) {
		c := ctx.DepGraph.Containers[id]
		if c == nil || !c.IsNative() || c.IsLinked() || c.IsLocalPath() {
			continue
		}
		fetched = append(fetched, FetchedPackage{
			Section: string(resolver.LockSectionContainer),
			Name:    id,
			Version: src.containerVersions[id],
			Commit:  src.containerCommits[id],
			SrcDir:  src.containerTrees[id],
		})
	}
	for _, name := range ctx.Resolver.GetOrder() {
		if !needed[name] {
			continue
		}
		node := ctx.DepGraph.Packages[name]
		if node == nil || !node.HasOwnGit() || isLocalSourceLink(node) {
			continue
		}
		srcDir := cmp.Or(src.sourceSeeds[name], src.effectiveSrcDir(name))
		fetched = append(fetched, FetchedPackage{
			Section: string(resolver.LockSectionSource),
			Name:    name,
			Version: src.sourceVersions[name],
			Commit:  src.sourceCommits[name],
			SrcDir:  srcDir,
		})
	}

	if onFetched != nil {
		onFetched(fetched)
	}

	if err := src.applyPatchesToNeeded(); err != nil {
		return nil, err
	}

	slices.SortFunc(fetched, func(a, b FetchedPackage) int {
		return cmp.Or(cmp.Compare(a.Section, b.Section), cmp.Compare(a.Name, b.Name))
	})
	if fetched == nil {
		fetched = []FetchedPackage{}
	}
	return &DepsFetchResult{Packages: fetched}, nil
}
