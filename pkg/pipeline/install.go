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
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/resolver"
)

const InstallOwnershipMarker = ".vmake-install"

type InstallOptions struct {
	Prefix       string
	InstallType  string
	StorageRoots []string
}

type unitInstallOptions struct {
	InstallOptions
	unifiedPrefix string
}

func (o unitInstallOptions) packagePrefix(prefix string, paths *Paths) (string, error) {
	if o.Prefix != "" || prefix == "" {
		return "", nil
	}
	if o.unifiedPrefix != "" {
		if !filepath.IsAbs(prefix) || CanonicalInstallPath(prefix) != CanonicalInstallPath(o.unifiedPrefix) {
			return "", fmt.Errorf("multi-unit installs require one prefix; use SetInstallDir or AddInstalls subpaths, or pass --prefix to override SetPrefix(%q)", prefix)
		}
		return "", nil
	}
	if !filepath.IsAbs(prefix) {
		return "", fmt.Errorf("use an absolute install prefix or SetInstallDir for a relative subdirectory, got %q", prefix)
	}
	projectDir := ""
	if paths != nil {
		projectDir = paths.ProjectDir
	}
	target, defaultInstall, _, err := validateInstallPrefixPath(prefix, projectDir, o.StorageRoots...)
	if err != nil {
		return "", err
	}
	if err := validateInstallPrefixOwnership(target, defaultInstall); err != nil {
		return "", err
	}
	if err := markInstallPrefix(target, defaultInstall); err != nil {
		return "", err
	}
	return target, nil
}

func markInstallPrefix(target, defaultInstall string) error {
	if defaultInstall != "" && fs.WithinDir(defaultInstall, target) {
		return nil
	}
	marker, err := fs.ResolveInstallDestination(target, InstallOwnershipMarker)
	if err != nil {
		return err
	}
	if info, err := os.Lstat(marker); err == nil && info.Mode().IsRegular() {
		return nil
	}
	if err := fs.EnsureDir(target); err != nil {
		return err
	}
	if err := os.WriteFile(marker, []byte("vmake\n"), 0644); err != nil {
		return fmt.Errorf("write install prefix marker: %w", err)
	}
	return nil
}

func RunInstall(ctx *RuntimeContext, result *BuildResult, opts InstallOptions) error {
	if ctx.Context != nil && ctx.Context.Err() != nil {
		return ctx.Context.Err()
	}

	projectDir := ""
	if ctx.Paths != nil {
		projectDir = ctx.Paths.ProjectDir
	}
	effectivePrefix := opts.Prefix
	if effectivePrefix == "" {
		effectivePrefix = filepath.Join(projectDir, "install")
	}

	vlog.Info("")
	vlog.Info("Installing...")

	result.InstallFiles = nil
	if err := replaceInstallPrefix(ctx.Context, effectivePrefix, projectDir, opts.StorageRoots, func() error {
		return installIntoPrefix(ctx, result, opts, effectivePrefix)
	}); err != nil {
		result.InstallFiles = nil
		return err
	}
	vlog.Info("")
	vlog.Info("Install succeeded!")
	return nil
}

func installIntoPrefix(ctx *RuntimeContext, result *BuildResult, opts InstallOptions, effectivePrefix string) (err error) {
	defer scriptcall.Recover(&err)
	projectDir := ""
	if ctx.Paths != nil {
		projectDir = ctx.Paths.ProjectDir
	}
	defaultPrefix := ""
	if projectDir != "" {
		defaultPrefix = CanonicalInstallPath(filepath.Join(projectDir, "install"))
	}
	targetPrefix := ""
	if absolute, err := filepath.Abs(effectivePrefix); err == nil {
		targetPrefix = CanonicalInstallPath(absolute)
	} else {
		targetPrefix = CanonicalInstallPath(effectivePrefix)
	}
	if err := markInstallPrefix(targetPrefix, defaultPrefix); err != nil {
		return err
	}

	var outputs build.InstallOutputs
	if result.filteredPlan != nil {
		outputs, err = result.filteredPlan.installOutputs()
		if err != nil {
			return err
		}
	}
	if result.MultiUnit {
		if err := installMultiUnitIntoPrefix(ctx, result, opts, effectivePrefix, outputs); err != nil {
			return err
		}
	} else {
		files, err := runUnitInstaller(ctx, singleUnitBuildResult(ctx, result, result.GlobalValues), effectivePrefix, unitInstallOptions{InstallOptions: opts}, outputs)
		if err != nil {
			return err
		}
		result.InstallFiles = files
	}
	if err := WriteManifest(ctx, result, effectivePrefix); err != nil {
		return fmt.Errorf("write manifest: %w", err)
	}
	if !result.MultiUnit && ctx.Context != nil && ctx.Context.Err() != nil {
		return ctx.Context.Err()
	}
	return nil
}

func singleUnitBuildResult(ctx *RuntimeContext, result *BuildResult, globalValues map[string]any) UnitBuildResult {
	return UnitBuildResult{
		AllTargets:       result.AllTargets,
		Graph:            result.Graph,
		PkgDirs:          result.PkgDirs,
		Layouts:          result.Layouts,
		GlobalValues:     globalValues,
		TcName:           result.TcName,
		TargetOS:         result.TargetOS,
		BuildCtxs:        result.BuildCtxs,
		TargetPlacements: result.TargetPlacements,
		BuildClosure:     result.BuildClosure,
		InstallClosure:   result.InstallClosure,
		Ctx:              ctx,
	}
}

func runUnitInstaller(ctx *RuntimeContext, u UnitBuildResult, destPrefix string, opts unitInstallOptions, outputs build.InstallOutputs) ([]build.InstalledFile, error) {
	installer := build.NewArtifactInstaller(u.Graph, u.PkgDirs, destPrefix)
	installer.Outputs = outputs
	installer.SetInstallType(opts.InstallType)
	if u.InstallClosure.Active != nil {
		installer.SetClosure(u.InstallClosure)
	}
	if err := installUnitPackages(ctx, u, installer, opts); err != nil {
		return nil, err
	}
	if ctx.Context != nil && ctx.Context.Err() != nil {
		return nil, ctx.Context.Err()
	}
	if err := installer.InstallAll(ctx.Context); err != nil {
		return nil, err
	}
	return installer.InstalledFiles(), nil
}

func installUnitPackages(rootCtx *RuntimeContext, u UnitBuildResult, installer *build.ArtifactInstaller, opts unitInstallOptions) error {
	uCtx := u.Ctx
	if uCtx == nil {
		uCtx = rootCtx
	}
	for _, name := range uCtx.DepGraph.Order {
		if rootCtx.Context != nil && rootCtx.Context.Err() != nil {
			return rootCtx.Context.Err()
		}
		node := uCtx.DepGraph.Packages[name]
		if node == nil || node.Pkg == nil || u.BuildCtxs[name] == nil {
			continue
		}
		if err := installPackageInto(uCtx, name, node, u, installer, uCtx.facts().options[name], opts); err != nil {
			return err
		}
	}
	return nil
}

func InstallOnePackage(ctx *RuntimeContext, name string, node *resolver.PackageNode, result *BuildResult, installer *build.ArtifactInstaller, globalValues map[string]any, options map[string]*api.Option, prefixOverride string) error {
	return installPackageInto(ctx, name, node, singleUnitBuildResult(ctx, result, globalValues), installer, options, unitInstallOptions{InstallOptions: InstallOptions{Prefix: prefixOverride}})
}

func installPackageInto(ctx *RuntimeContext, name string, node *resolver.PackageNode, unit UnitBuildResult, installer *build.ArtifactInstaller, options map[string]*api.Option, opts unitInstallOptions) error {
	values, err := PackageConfigValues(ctx, name, unit.GlobalValues)
	if err != nil {
		return err
	}

	buildCtx := unit.BuildCtxs[name]
	if buildCtx == nil {
		return fmt.Errorf("package %s was not declared in this build", name)
	}

	if options == nil && ctx != nil {
		options = ctx.facts().options[name]
	}
	pkgDirs := api.PkgDirs{}
	if d := unit.PkgDirs[name]; d != nil {
		pkgDirs = *d
	}
	targetOS := buildCtx.TargetOS()
	if targetOS == "" {
		targetOS = unit.TargetOS
	}
	phaseFacts, err := ctx.packagePhaseFacts(packagePhaseFactsInput{
		Phase:      api.BindPhaseInstall,
		Name:       name,
		Node:       node,
		Dirs:       pkgDirs,
		SrcCodeDir: buildCtx.SourceDir(),
		Toolchain:  api.BindBuildContextToolchain(buildCtx),
		Platform:   api.Platform{OS: targetOS, Triple: buildCtx.TargetTriple()},
		Context:    ctx.Context,
	})
	if err != nil {
		return err
	}
	installRes, err := api.BindEvalInstall(api.BindLifecycleInput{
		WorkDir:        pkgDirs.SourceDir,
		Options:        options,
		VisibleGlobals: visibleGlobalOptionsFor(ctx, node, options, ctx.facts().globalOptions),
		Values:         values,
		GlobalValues:   visibleGlobalValuesFor(ctx, node, options, ctx.facts().globalOptions, unit.GlobalValues),
		Facts:          phaseFacts,
	})
	if err != nil {
		return err
	}

	installItems := installRes.Items
	installItems = append(installItems, buildCtx.GetInstallItems()...)

	var installFilter api.InstallFilterFunc
	if installRes.Filter != nil {
		installFilter = installRes.Filter
	} else if buildCtx.GetInstallFilter() != nil {
		installFilter = buildCtx.GetInstallFilter()
	}

	prefix, err := opts.packagePrefix(installRes.Prefix, ctx.Paths)
	if err != nil {
		return fmt.Errorf("package %s: SetPrefix: %w", name, err)
	}

	placements := make(map[string]build.ArtifactPlacement)
	for targetName := range unit.AllTargets[name] {
		if placement, ok := unit.TargetPlacements[name+":"+targetName]; ok {
			placements[targetName] = placement
		}
	}
	buildDir := ""
	if layout := unit.Layouts[name]; layout != nil {
		buildDir = layout.Dirs.BuildDir
	}
	installer.SetPackageInfo(name, &build.PkgInstallInfo{
		Prefix:        prefix,
		PrefixSet:     prefix != "",
		Targets:       unit.AllTargets[name],
		InstallItems:  installItems,
		BuildDir:      buildDir,
		TcName:        unit.TcName,
		TargetOS:      targetOS,
		Placements:    placements,
		InstallFilter: installFilter,
	})
	return nil
}

func ValidateInstallPrefix(prefix, projectDir string, storageRoots ...string) error {
	target, defaultInstall, _, err := validateInstallPrefixPath(prefix, projectDir, storageRoots...)
	if err != nil {
		return err
	}
	return validateInstallPrefixOwnership(target, defaultInstall)
}

func validateInstallPrefixPath(prefix, projectDir string, storageRoots ...string) (target, defaultInstall, projectRoot string, err error) {
	if strings.TrimSpace(prefix) == "" {
		return "", "", "", fmt.Errorf("install prefix is empty")
	}
	absolute, err := filepath.Abs(prefix)
	if err != nil {
		return "", "", "", fmt.Errorf("resolve install prefix %q: %w", prefix, err)
	}
	target = CanonicalInstallPath(absolute)
	if filepath.Dir(target) == target {
		return "", "", "", fmt.Errorf("refusing to clean filesystem root %q as install prefix", target)
	}
	if linkInfo, lstatErr := os.Lstat(absolute); lstatErr == nil {
		if linkInfo.Mode()&os.ModeSymlink != 0 {
			info, statErr := os.Stat(absolute)
			if statErr != nil || !info.IsDir() {
				return "", "", "", fmt.Errorf("refusing to clean install prefix %q: it is not a directory", target)
			}
		} else if !linkInfo.IsDir() {
			return "", "", "", fmt.Errorf("refusing to clean install prefix %q: it is not a directory", target)
		}
	}
	protected := make([]string, 0, 4)
	if cwd, err := os.Getwd(); err == nil {
		protected = append(protected, cwd)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		protected = append(protected, home)
	}
	if projectDir != "" {
		protected = append(protected, projectDir)
		if absProject, err := filepath.Abs(projectDir); err == nil {
			projectRoot = CanonicalInstallPath(absProject)
		}
	}
	for _, path := range protected {
		absProtected, err := filepath.Abs(path)
		if err != nil {
			continue
		}
		path = CanonicalInstallPath(absProtected)
		if target == path || InstallPathAncestor(target, path) {
			return "", "", "", fmt.Errorf("refusing to clean %q as install prefix: it is %q or one of its ancestors", target, path)
		}
	}
	for _, path := range storageRoots {
		if strings.TrimSpace(path) == "" {
			continue
		}
		absStorage, err := filepath.Abs(path)
		if err != nil {
			continue
		}
		path = CanonicalInstallPath(absStorage)
		if target == path || InstallPathAncestor(path, target) || InstallPathAncestor(target, path) {
			return "", "", "", fmt.Errorf("refusing to clean %q as install prefix: it overlaps vmake storage %q", target, path)
		}
	}
	if projectRoot != "" {
		defaultInstall = CanonicalInstallPath(filepath.Join(projectRoot, "install"))
		if target != defaultInstall && !InstallPathAncestor(defaultInstall, target) && InstallPathAncestor(projectRoot, target) {
			return "", "", "", fmt.Errorf("refusing to clean %q as install prefix: it is inside project root %q; use the default install directory or a path outside the project", target, projectRoot)
		}
	}
	return target, defaultInstall, projectRoot, nil
}

func validateInstallPrefixOwnership(target, defaultInstall string) error {
	if target != defaultInstall && !InstallPathAncestor(defaultInstall, target) {
		if info, err := os.Stat(target); err == nil && info.IsDir() && !installPrefixEmpty(target) && !fs.FileExists(filepath.Join(target, InstallOwnershipMarker)) {
			return fmt.Errorf("refusing to clean non-empty custom install prefix %q: use a new/empty directory or remove it manually; vmake only reuses directories carrying %s", target, InstallOwnershipMarker)
		}
	}
	return nil
}

func installPrefixEmpty(path string) bool {
	entries, err := os.ReadDir(path)
	return err == nil && len(entries) == 0
}

func CanonicalInstallPath(path string) string {
	path = filepath.Clean(path)
	for parent := path; ; parent = filepath.Dir(parent) {
		if resolved, err := filepath.EvalSymlinks(parent); err == nil {
			suffix, err := filepath.Rel(parent, path)
			if err == nil {
				return filepath.Join(resolved, suffix)
			}
		}
		if parent == filepath.Dir(parent) {
			return path
		}
	}
}

func InstallPathAncestor(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
