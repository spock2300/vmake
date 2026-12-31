package pipeline

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/internal/scriptcall"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/kconfig"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/resolver"
)

type PkgCleanEntry struct {
	Dir  string
	Name string
}

type CleanOptions struct {
	ProjectOpened       bool
	CleanAll            bool
	Units               []string
	KeepCompileDatabase bool
}

// RunCleanUnits runs clean with optional --unit filtering (non-expanding: cleans
// only the explicitly named units without expanding upstream DAG dependencies).
func RunCleanUnits(ctx *RuntimeContext, opts CleanOptions) error {
	if ctx != nil {
		if err := kconfig.CheckRecovery(ctx.WorkDir); err != nil {
			return err
		}
	}
	if !opts.ProjectOpened && !opts.CleanAll {
		return fmt.Errorf("project configuration is unavailable; run 'vmake clean --all' or 'vmake distclean' to remove every build directory")
	}
	if len(opts.Units) > 0 && opts.CleanAll {
		return fmt.Errorf("--unit cannot be combined with --all")
	}
	isMulti := ctx != nil && ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit
	if !isMulti && len(opts.Units) > 0 {
		return ErrUnitFilterSingleUnit
	}

	if opts.CleanAll {
		if opts.ProjectOpened {
			vlog.Info("")
			vlog.Info("Executing OnClean...")
			if err := ExecuteCleanHooks(ctx, false, true, false); err != nil {
				vlog.Error("Skipping OnClean: %v", err)
			}
		}
		if err := CleanAllPackages(ctx); err != nil {
			return err
		}
		if !opts.KeepCompileDatabase {
			RemoveStaleCompileDatabase(ctx)
		}
		return nil
	}

	type cleanUnit struct {
		name string
		ctx  *RuntimeContext
	}
	var targets []cleanUnit
	if !isMulti {
		targets = []cleanUnit{{name: "", ctx: ctx}}
	} else {
		resolved := ctx.ResolvedConfig
		targetNames := resolved.UnitOrder
		if len(opts.Units) > 0 {
			for _, u := range opts.Units {
				if _, ok := resolved.UnitMap[u]; !ok {
					return fmt.Errorf("unknown build unit %q (available: %s)", u, strings.Join(resolved.UnitOrder, ", "))
				}
			}
			targetNames = dedupeStrings(opts.Units)
		}
		_, unitsByName, _, err := ctx.Workspace().prepareUnitContexts(EvaluateOptions{
			Resolved:       resolved,
			RequestedUnits: targetNames,
		})
		if err != nil {
			return err
		}
		targets = make([]cleanUnit, 0, len(targetNames))
		for _, uName := range targetNames {
			uCtx := unitsByName[uName]
			if err := ApplyConfigured(uCtx); err != nil {
				return fmt.Errorf("unit %q: %w", uName, err)
			}
			targets = append(targets, cleanUnit{name: uName, ctx: uCtx})
		}
	}

	vlog.Info("")
	vlog.Info("Executing OnClean...")

	cleanedDirs := make(map[string]bool)
	pkgDirsAll := make(map[string]*api.PkgDirs)
	var singleInsp *Inspection

	for _, target := range targets {
		insp, err := InspectWithOptions(target.ctx, InspectOptions{SkipUnresolvedPackages: true, FilterDeps: true, FreezeDeps: true})
		if err != nil {
			if target.name != "" {
				return fmt.Errorf("unit %q: %w", target.name, err)
			}
			return err
		}
		if !isMulti {
			singleInsp = insp
		}
		dirLookup := PackageDirsOf(insp)
		for _, name := range target.ctx.Resolver.GetOrder() {
			node := target.ctx.DepGraph.Packages[name]
			if node == nil || node.Source == nil || (insp.Needed() != nil && !insp.needed[name]) {
				continue
			}
			d := dirLookup(name)
			if d == nil || d.BuildDir == "" {
				continue
			}
			pkgDirsAll[name] = d
			key := name + "\x00" + d.BuildDir
			if cleanedDirs[key] {
				continue
			}
			cleanedDirs[key] = true
			view, _ := insp.Package(name)
			if err := evalPackageCleanHook(target.ctx, name, node, view, insp.GlobalValues); err != nil {
				if target.name != "" {
					return fmt.Errorf("unit %q OnClean: %w", target.name, err)
				}
				return fmt.Errorf("OnClean: %w", err)
			}
			cleanPackageBuildDir(node, name, d.BuildDir)
		}
	}

	if !opts.KeepCompileDatabase {
		RemoveStaleCompileDatabase(ctx)
		dirFn := func(name string) *api.PkgDirs { return pkgDirsAll[name] }
		if !isMulti && singleInsp != nil {
			dirFn = PackageDirsOf(singleInsp)
		}
		if remaining := RemainingBuildDirectories(ctx, dirFn); remaining > 0 {
			vlog.Info("Note: %d build director(ies) for other configurations remain; use 'vmake clean --all' or 'vmake distclean' to remove them.", remaining)
		}
	}
	vlog.Info("Clean completed!")
	return nil
}

func CleanAllPackages(ctx *RuntimeContext) error {
	root, err := fs.CanonicalPath(ctx.WorkDir)
	if err != nil {
		return err
	}
	entries, err := scanPackages(root, true)
	if err != nil {
		return err
	}
	var selected []PkgCleanEntry
	if ctx.Resolver != nil {
		selected = CollectCleanEntries(ctx)
	}
	var roots []string
	if ctx.DepGraph != nil {
		if local := ctx.DepGraph.Containers[api.LocalContainerID]; local != nil && local.Manifest != nil {
			roots = append(roots, local.Manifest.Roots...)
			roots = append(roots, local.Manifest.DevRoots...)
		}
	} else if manifest, ok, err := buildscript.LoadManifest(root); err == nil && ok && manifest != nil {
		roots = append(roots, manifest.Roots...)
		roots = append(roots, manifest.DevRoots...)
	}
	roots = append(roots, config.CollectAllConfigRoots(root)...)
	for _, name := range roots {
		rel, local := api.LocalRelPath(name)
		if !local || !filepath.IsLocal(filepath.FromSlash(rel)) || api.ValidatePackageRef(name) != nil {
			continue
		}
		dir := filepath.Join(root, filepath.FromSlash(rel))
		if info, err := os.Stat(dir); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		} else if !info.IsDir() {
			continue
		}
		subEntries, err := scanPackages(dir, true)
		if err != nil {
			return err
		}
		for _, sub := range subEntries {
			subRel, err := filepath.Rel(root, sub.Dir)
			if err != nil || !filepath.IsLocal(subRel) {
				continue
			}
			selected = append(selected, PkgCleanEntry{Dir: sub.Dir, Name: localPackageIDForRel(subRel)})
		}
	}
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		seen[entry.Dir] = true
	}
	for _, entry := range selected {
		path, err := fs.CanonicalPath(entry.Dir)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err == nil && filepath.IsLocal(rel) && !seen[path] {
			seen[path] = true
			entries = append(entries, PkgCleanEntry{Dir: path, Name: entry.Name})
		}
	}
	CleanAllBuildDirs(root, api.LocalContainerID)
	cleanCentralizedSubpkgBuildDirs(root, entries)
	for _, pkg := range entries {
		if pkg.Dir == root {
			continue
		}
		CleanAllBuildDirs(pkg.Dir, pkg.Name)
	}
	if store := ctx.sourceStore(); store != nil {
		_ = store.ReleaseOutputsAll()
	}
	vlog.Info("Clean completed!")
	return nil
}

func cleanPackageBuildDir(node *resolver.PackageNode, name, buildDir string) {
	dir := buildDir
	if !node.IsLocal() {
		dir = filepath.Dir(buildDir)
	}
	CleanDir(dir, name, filepath.Base(dir))
	if node != nil && node.IsLocal() {
		pruneEmptySubpkgDirs(dir)
	}
}

func pruneEmptySubpkgDirs(keyDirPath string) {
	pkgBase := filepath.Dir(keyDirPath)
	pkgsRoot := filepath.Dir(pkgBase)
	if filepath.Base(pkgsRoot) != build.LocalPackagesBuildRoot {
		return
	}
	_ = os.Remove(pkgBase)
	_ = os.Remove(pkgsRoot)
}

func cleanCentralizedSubpkgBuildDirs(projectRoot string, entries []PkgCleanEntry) {
	pkgsRoot := filepath.Join(projectRoot, "build", build.LocalPackagesBuildRoot)
	pkgDirs, err := os.ReadDir(pkgsRoot)
	if err != nil {
		return
	}
	nameBySlug := make(map[string]string, len(entries))
	for _, entry := range entries {
		if rel, ok := api.LocalRelPath(entry.Name); ok && rel != "" {
			nameBySlug[build.LocalPkgDir(rel)] = entry.Name
		}
	}
	for _, pkgEntry := range pkgDirs {
		if !pkgEntry.IsDir() {
			continue
		}
		slug := pkgEntry.Name()
		pkgName := nameBySlug[slug]
		if pkgName == "" {
			pkgName = api.LocalContainerID + slug
		}
		pkgBase := filepath.Join(pkgsRoot, slug)
		keyEntries, err := os.ReadDir(pkgBase)
		if err != nil {
			continue
		}
		for _, keyEntry := range keyEntries {
			if keyEntry.IsDir() && build.IsBuildKeyDir(keyEntry.Name()) {
				CleanDir(filepath.Join(pkgBase, keyEntry.Name()), pkgName, keyEntry.Name())
			}
		}
		_ = os.Remove(pkgBase)
	}
	_ = os.Remove(pkgsRoot)
}

func localPackageIDForRel(rel string) string {
	if rel == "." {
		return api.LocalContainerID
	}
	return api.LocalContainerID + filepath.ToSlash(rel)
}

func PackageDirsOf(insp *Inspection) func(name string) *api.PkgDirs {
	return func(name string) *api.PkgDirs {
		if insp == nil {
			return nil
		}
		if view, ok := insp.Package(name); ok && !view.Skipped {
			return view.Dirs
		}
		return nil
	}
}

func RemainingBuildDirectories(ctx *RuntimeContext, dirsFor func(name string) *api.PkgDirs) int {
	active := make(map[string]map[string]bool)
	mark := func(parent, key string) {
		if active[parent] == nil {
			active[parent] = make(map[string]bool)
		}
		if key != "" {
			active[parent][key] = true
		}
	}
	projectRoot := projectRootForLocal(ctx, nil)
	for _, name := range ctx.Resolver.GetOrder() {
		node := ctx.DepGraph.Packages[name]
		if node == nil || node.Source == nil {
			continue
		}
		var dirs *api.PkgDirs
		if dirsFor != nil {
			dirs = dirsFor(name)
		}
		if node.IsLocal() {
			root := projectRoot
			if root == "" {
				root = projectRootForLocal(ctx, node)
			}
			if projectRoot == "" {
				projectRoot = root
			}
			key := ""
			parent := build.LocalBuildBase(root, name)
			if dirs != nil && dirs.BuildDir != "" {
				key = filepath.Base(dirs.BuildDir)
				parent = filepath.Dir(dirs.BuildDir)
			}
			mark(parent, key)
			continue
		}
		if dirs == nil || dirs.BuildDir == "" {
			continue
		}
		keyDir := filepath.Dir(dirs.BuildDir)
		mark(filepath.Dir(keyDir), filepath.Base(keyDir))
	}
	if projectRoot != "" {
		mark(filepath.Join(projectRoot, "build"), "")
		pkgsRoot := filepath.Join(projectRoot, "build", build.LocalPackagesBuildRoot)
		if entries, err := os.ReadDir(pkgsRoot); err == nil {
			for _, entry := range entries {
				if entry.IsDir() {
					mark(filepath.Join(pkgsRoot, entry.Name()), "")
				}
			}
		}
	}

	total := 0
	for parent, current := range active {
		entries, err := os.ReadDir(parent)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() && build.IsBuildKeyDir(entry.Name()) && !current[entry.Name()] {
				total++
			}
		}
	}
	return total
}

func RemoveStaleCompileDatabase(ctx *RuntimeContext) {
	if ctx == nil || ctx.Paths == nil || ctx.Paths.ProjectDir == "" {
		return
	}
	RemoveIfExists(filepath.Join(ctx.Paths.ProjectDir, "build", "compile_commands.json"), "", "build/compile_commands.json", false)
}

var cleanScanSkipDirs = map[string]bool{
	".git": true, ".vmake": true, ".vmake_deps": true,
	"build": true, "install": true, "out": true, "node_modules": true,
}

func scanPackages(workDir string, skipNestedProjects bool) ([]PkgCleanEntry, error) {
	root, err := filepath.Abs(workDir)
	if err != nil {
		return nil, err
	}
	var entries []PkgCleanEntry
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if path != root {
				if cleanScanSkipDirs[d.Name()] {
					return filepath.SkipDir
				}
				if skipNestedProjects {
					for _, marker := range []string{".git", ".vmake", buildscript.ManifestFileName} {
						if _, err := os.Lstat(filepath.Join(path, marker)); err == nil {
							return filepath.SkipDir
						} else if !os.IsNotExist(err) {
							return err
						}
					}
				}
			}
			return nil
		}
		if d.Name() != "build.go" {
			return nil
		}
		dir := filepath.Dir(path)
		rel, relErr := filepath.Rel(root, dir)
		if relErr != nil {
			return relErr
		}
		entries = append(entries, PkgCleanEntry{Dir: dir, Name: localPackageIDForRel(rel)})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return entries, nil
}

func CollectCleanEntries(ctx *RuntimeContext) []PkgCleanEntry {
	var entries []PkgCleanEntry
	for _, name := range ctx.Resolver.GetOrder() {
		node := ctx.DepGraph.Packages[name]
		if node.Source != nil && node.IsLocal() {
			entries = append(entries, PkgCleanEntry{Dir: node.Source.Dir, Name: name})
		}
	}
	return entries
}

func evalPackageCleanHook(ctx *RuntimeContext, name string, node *resolver.PackageNode, view PackageView, globalValues map[string]any) error {
	if node == nil || node.Pkg == nil || !api.BindPackageInfo(node.Pkg).HasClean || view.Dirs == nil || view.Dirs.BuildDir == "" {
		return nil
	}
	var platform api.Platform
	if view.Platform != nil {
		platform = *view.Platform
	}
	values, err := PackageConfigValues(ctx, name, globalValues)
	if err != nil {
		return err
	}
	srcDir := view.SourceDir()
	if srcDir == "" {
		srcDir = packageSourceTree(ctx, name, node)
	}
	pkgOpts := ctx.facts().options[name]
	phaseFacts, err := ctx.packagePhaseFacts(packagePhaseFactsInput{
		Phase:        api.BindPhaseClean,
		Name:         name,
		Node:         node,
		Dirs:         *view.Dirs,
		SourceDir:    srcDir,
		Toolchain:    view.Toolchain,
		Platform:     platform,
		PlatformBase: globalValues,
		Context:      ctx.Context,
	})
	if err != nil {
		return err
	}
	return api.BindEvalClean(api.BindLifecycleInput{
		WorkDir:        view.Dirs.RecipeDir,
		Options:        pkgOpts,
		VisibleGlobals: visibleGlobalOptionsFor(ctx, node, pkgOpts, ctx.facts().globalOptions),
		Values:         values,
		GlobalValues:   visibleGlobalValuesFor(ctx, node, pkgOpts, ctx.facts().globalOptions, globalValues),
		Facts:          phaseFacts,
	})
}

func ExecuteCleanHooks(ctx *RuntimeContext, localOnly, skipUnresolved, filterDeps bool) (err error) {
	defer scriptcall.Recover(&err)
	var insp *Inspection
	for _, name := range ctx.Resolver.GetOrder() {
		node := ctx.DepGraph.Packages[name]
		if node.Pkg == nil || node.Source == nil {
			continue
		}
		if localOnly && !node.IsLocal() {
			continue
		}
		if !api.BindPackageInfo(node.Pkg).HasClean {
			continue
		}
		if insp == nil {
			var err error
			insp, err = InspectWithOptions(ctx, InspectOptions{SkipUnresolvedPackages: skipUnresolved, FilterDeps: filterDeps, FreezeDeps: filterDeps})
			if err != nil {
				return fmt.Errorf("OnClean: %w", err)
			}
		}
		view, ok := insp.Package(name)
		if !ok || view.Skipped || (filterDeps && insp.Needed() != nil && !view.Needed) || view.Dirs.BuildDir == "" {
			continue
		}
		if err := evalPackageCleanHook(ctx, name, node, view, insp.GlobalValues); err != nil {
			return fmt.Errorf("OnClean: %w", err)
		}
	}
	return nil
}

func CleanDir(path, pkgName, label string) bool {
	if !fs.FileExists(path) {
		return false
	}
	if err := fs.RemoveAll(path); err != nil {
		vlog.Error("Failed to clean %s/%s: %v", pkgName, label, err)
		return false
	}
	vlog.Info("Cleaned %s/%s/", pkgName, label)
	return true
}

func RemoveIfExists(path, pkgName, label string, isDir bool) {
	if !fs.FileExists(path) {
		return
	}
	var err error
	if isDir {
		err = fs.RemoveAll(path)
	} else {
		err = os.Remove(path)
	}
	if err != nil {
		if pkgName != "" {
			vlog.Error("Failed to clean %s/%s: %v", pkgName, label, err)
		} else {
			vlog.Error("Failed to clean %s: %v", label, err)
		}
		return
	}
	if pkgName != "" {
		vlog.Info("Cleaned %s/%s", pkgName, label)
	} else {
		vlog.Info("Cleaned %s", label)
	}
}

func CleanAllBuildDirs(dir, pkgName string) {
	buildBase := filepath.Join(dir, "build")
	if info, err := os.Lstat(buildBase); err != nil || !info.IsDir() {
		return
	}
	entries, err := os.ReadDir(buildBase)
	if err != nil {
		return
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !build.IsBuildKeyDir(name) {
			continue
		}

		CleanDir(filepath.Join(buildBase, name), pkgName, name)
	}
}
