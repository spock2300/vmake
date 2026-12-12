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

// RunCleanUnits runs clean with optional --unit filtering (non-expanding: cleans
// only the explicitly named units without expanding upstream DAG dependencies).
func RunCleanUnits(ctx *RuntimeContext, projectOpened, cleanAll bool, units []string) error {
	if ctx != nil {
		if err := kconfig.CheckRecovery(ctx.WorkDir); err != nil {
			return err
		}
	}
	if !projectOpened && !cleanAll {
		return fmt.Errorf("project configuration is unavailable; run 'vmake clean --all' or 'vmake distclean' to remove every build directory")
	}
	if len(units) > 0 && cleanAll {
		return fmt.Errorf("--unit cannot be combined with --all")
	}
	isMulti := ctx != nil && ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit
	if !isMulti && len(units) > 0 {
		return ErrUnitFilterSingleUnit
	}

	if cleanAll {
		if projectOpened {
			vlog.Info("")
			vlog.Info("Executing OnClean...")
			if err := ExecuteCleanHooks(ctx, false, true, false); err != nil {
				vlog.Error("Skipping OnClean: %v", err)
			}
		}
		if err := CleanAllPackages(ctx); err != nil {
			return err
		}
		RemoveStaleCompileDatabase(ctx)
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
		if len(units) > 0 {
			seen := make(map[string]bool, len(units))
			targetNames = make([]string, 0, len(units))
			for _, u := range units {
				if _, ok := resolved.UnitMap[u]; !ok {
					return fmt.Errorf("unknown build unit %q (available: %s)", u, strings.Join(resolved.UnitOrder, ", "))
				}
				if !seen[u] {
					seen[u] = true
					targetNames = append(targetNames, u)
				}
			}
		}
		targets = make([]cleanUnit, 0, len(targetNames))
		for _, uName := range targetNames {
			uCtx := newUnitRuntimeContext(ctx, resolved.UnitMap[uName])
			if err := Configure(uCtx); err != nil {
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
			if node.IsLocal() {
				CleanDir(d.BuildDir, name, filepath.Base(d.BuildDir))
			} else {
				output := filepath.Dir(d.BuildDir)
				CleanDir(output, name, filepath.Base(output))
			}
		}
	}

	RemoveStaleCompileDatabase(ctx)
	dirFn := func(name string) *api.PkgDirs { return pkgDirsAll[name] }
	if !isMulti && singleInsp != nil {
		dirFn = PackageDirsOf(singleInsp)
	}
	if remaining := RemainingBuildDirectories(ctx, dirFn); remaining > 0 {
		vlog.Info("Note: %d build director(ies) for other configurations remain; use 'vmake clean --all' or 'vmake distclean' to remove them.", remaining)
	}
	vlog.Info("Clean completed!")
	return nil
}

func RunClean(ctx *RuntimeContext, projectOpened, cleanAll bool) error {
	return RunCleanUnits(ctx, projectOpened, cleanAll, nil)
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
			pkgName := api.LocalContainerID
			if subRel != "." {
				pkgName = api.LocalContainerID + filepath.ToSlash(subRel)
			}
			selected = append(selected, PkgCleanEntry{Dir: sub.Dir, Name: pkgName})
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
	return CleanPackages(entries, ctx, true)
}

func CleanPackages(entries []PkgCleanEntry, ctx *RuntimeContext, cleanAll bool) error {
	_, err := CleanPackagesInspection(entries, ctx, cleanAll)
	return err
}

func CleanPackagesInspection(entries []PkgCleanEntry, ctx *RuntimeContext, cleanAll bool) (*Inspection, error) {
	if cleanAll {
		for _, pkg := range entries {
			CleanAllBuildDirs(pkg.Dir, pkg.Name)
		}
		if store := ctx.sourceStore(); store != nil {
			_ = store.ReleaseOutputsAll()
		}
		vlog.Info("Clean completed!")
		return nil, nil
	}

	insp, err := InspectWithOptions(ctx, InspectOptions{SkipUnresolvedPackages: true, FilterDeps: true, FreezeDeps: true})
	if err != nil {
		return nil, err
	}

	for _, name := range ctx.Resolver.GetOrder() {
		node := ctx.DepGraph.Packages[name]
		if node == nil || node.Source == nil {
			continue
		}
		view, ok := insp.Package(name)
		if !ok || view.Skipped || (insp.Needed() != nil && !view.Needed) || view.Dirs.BuildDir == "" {
			continue
		}
		dirs := view.Dirs
		if node.IsLocal() {
			CleanDir(dirs.BuildDir, name, filepath.Base(dirs.BuildDir))
			continue
		}
		output := filepath.Dir(dirs.BuildDir)
		CleanDir(output, name, filepath.Base(output))
	}

	vlog.Info("Clean completed!")
	return insp, nil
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
			key := ""
			if dirs != nil && dirs.BuildDir != "" {
				key = filepath.Base(dirs.BuildDir)
			}
			mark(filepath.Join(node.Source.Dir, "build"), key)
			continue
		}
		if dirs == nil || dirs.BuildDir == "" {
			continue
		}
		keyDir := filepath.Dir(dirs.BuildDir)
		mark(filepath.Dir(keyDir), filepath.Base(keyDir))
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

func CleanOutputDirs(outDir, pkgName string) {
	owners, err := os.ReadDir(outDir)
	if err != nil {
		return
	}
	for _, owner := range owners {
		if !owner.IsDir() || strings.HasPrefix(owner.Name(), ".") {
			continue
		}
		ownerDir := filepath.Join(outDir, owner.Name())
		builds, err := os.ReadDir(ownerDir)
		if err != nil {
			continue
		}
		for _, build := range builds {
			if !build.IsDir() || strings.HasPrefix(build.Name(), ".") {
				continue
			}
			CleanDir(filepath.Join(ownerDir, build.Name()), pkgName, build.Name())
		}
	}
}

var cleanScanSkipDirs = map[string]bool{
	".git": true, ".vmake": true, ".vmake_deps": true,
	"build": true, "install": true, "out": true, "node_modules": true,
}

func ScanPackages(workDir string) ([]PkgCleanEntry, error) {
	return scanPackages(workDir, false)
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
		name := api.LocalContainerID
		if rel != "." {
			name = api.LocalContainerID + filepath.ToSlash(rel)
		}
		entries = append(entries, PkgCleanEntry{Dir: dir, Name: name})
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
	} else {
		var err error
		platform, err = PackagePlatform(ctx, name)
		if err != nil {
			return err
		}
	}
	values, err := PackageConfigValues(ctx, name, globalValues)
	if err != nil {
		return err
	}
	srcDir := view.SourceDir()
	if srcDir == "" {
		srcDir = packageSourceTree(ctx, name, node)
	}
	pkgOpts := ctx.allOptions[name]
	return api.BindEvalClean(api.BindLifecycleInput{
		WorkDir:        view.Dirs.SourceDir,
		Options:        pkgOpts,
		VisibleGlobals: visibleGlobalOptionsFor(ctx, node, pkgOpts, ctx.globalOptions),
		Values:         values,
		GlobalValues:   visibleGlobalValuesFor(ctx, node, pkgOpts, ctx.globalOptions, globalValues),
		Facts: api.BindPhaseFacts{
			Phase:               api.BindPhaseClean,
			Name:                name,
			Package:             node.Pkg,
			Dirs:                *view.Dirs,
			SrcCodeDir:          srcDir,
			Toolchain:           view.Toolchain,
			Platform:            platform,
			HostPackage:         isHostPackage(ctx, name),
			CompilerIndependent: isCompilerIndependent(ctx, name),
			Context:             ctx.Context,
		},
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
