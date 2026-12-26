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

const InstallOwnershipMarker = fs.InstallOwnershipMarker

type InstallOptions struct {
	Prefix       string
	InstallType  string
	StorageRoots []string
}

func inDefaultInstallTree(target, defaultInstall string) bool {
	return defaultInstall != "" && fs.WithinDir(defaultInstall, target)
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
	if err := replaceInstallPrefix(ctx.Context, effectivePrefix, projectDir, opts.StorageRoots, func(target string) error {
		return installIntoPrefix(ctx, result, opts, target)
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
		files, err := runUnitInstaller(ctx, singleUnitBuildResult(ctx, result, result.GlobalValues), effectivePrefix, opts, outputs)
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

func runUnitInstaller(ctx *RuntimeContext, u UnitBuildResult, destPrefix string, opts InstallOptions, outputs build.InstallOutputs) ([]build.InstalledFile, error) {
	installer := build.NewArtifactInstaller(u.Graph, u.PkgDirs, destPrefix)
	installer.Outputs = outputs
	installer.SetInstallType(opts.InstallType)
	if u.InstallClosure.Active != nil {
		installer.SetClosure(u.InstallClosure)
	}
	if err := installUnitPackages(ctx, u, installer); err != nil {
		return nil, err
	}
	if ctx.Context != nil && ctx.Context.Err() != nil {
		return nil, ctx.Context.Err()
	}
	check, err := installMetadataGuard(destPrefix)
	if err != nil {
		return nil, err
	}
	installer.CheckMetadata = check
	if err := installer.InstallAll(ctx.Context); err != nil {
		return nil, err
	}
	return installer.InstalledFiles(), nil
}

func installUnitPackages(rootCtx *RuntimeContext, u UnitBuildResult, installer *build.ArtifactInstaller) error {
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
		if err := installPackageInto(name, u, installer); err != nil {
			return err
		}
	}
	return nil
}

func InstallOnePackage(ctx *RuntimeContext, name string, _ *resolver.PackageNode, result *BuildResult, installer *build.ArtifactInstaller) error {
	return installPackageInto(name, singleUnitBuildResult(ctx, result, nil), installer)
}

func installPackageInto(name string, unit UnitBuildResult, installer *build.ArtifactInstaller) error {
	buildCtx := unit.BuildCtxs[name]
	if buildCtx == nil {
		return fmt.Errorf("package %s was not declared in this build", name)
	}

	targetOS := buildCtx.TargetOS()
	if targetOS == "" {
		targetOS = unit.TargetOS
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
		Targets:       unit.AllTargets[name],
		InstallItems:  api.BindBuildContextInstallItems(buildCtx),
		BuildDir:      buildDir,
		TcName:        unit.TcName,
		TargetOS:      targetOS,
		Placements:    placements,
		InstallFilter: api.BindBuildContextInstallFilter(buildCtx),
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
		defaultInstall = filepath.Join(projectRoot, "install")
		if !inDefaultInstallTree(target, defaultInstall) && InstallPathAncestor(projectRoot, target) {
			return "", "", "", fmt.Errorf("refusing to clean %q as install prefix: it is inside project root %q; use a real install/ directory or a path outside the project", target, projectRoot)
		}
	}
	return target, defaultInstall, projectRoot, nil
}

func validateInstallPrefixOwnership(target, defaultInstall string) error {
	marker, err := fs.InstallMarkerInfo(target)
	if err != nil || marker != nil || inDefaultInstallTree(target, defaultInstall) {
		return err
	}
	if info, err := os.Stat(target); err == nil && info.IsDir() && !installPrefixEmpty(target) {
		return fmt.Errorf("refusing to clean non-empty custom install prefix %q: use a new/empty directory or remove it manually; vmake only reuses directories carrying %s", target, InstallOwnershipMarker)
	}
	return nil
}

func installPrefixEmpty(path string) bool {
	entries, err := os.ReadDir(path)
	return err == nil && len(entries) == 0
}

func CanonicalInstallPath(path string) string {
	return fs.CanonicalInstallPath(path)
}

func InstallPathAncestor(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
