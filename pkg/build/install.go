package build

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/pkg/api"
	vlog "github.com/spock2300/vmake/pkg/log"
)

type PkgInstallInfo struct {
	Prefix        string
	PrefixSet     bool
	Targets       map[string]*api.Target
	InstallItems  []api.InstallItem
	BuildDir      string
	TcName        string
	TargetOS      string
	Placements    map[string]ArtifactPlacement
	InstallFilter api.InstallFilterFunc
}

type ArtifactInstaller struct {
	Outputs       InstallOutputs
	ctx           context.Context
	graph         *BuildGraph
	closure       TargetClosure
	pkgDirs       map[string]*api.PkgDirs
	pkgInfo       map[string]*PkgInstallInfo
	defaultPrefix string
	installType   string
	installed     map[string]bool
	files         []InstalledFile
}

// Only declared outputs can be excluded. Extra installs may also contain
// static resources, or refer to the same file via a link or different casing.
// Size only narrows the search; file identity decides ownership.
type InstallOutputs map[int64][]installOutput

type installOutput struct {
	info     os.FileInfo
	selected bool
}

func (s InstallOutputs) Record(p ArtifactPlacement, sourceDir string, selected bool) error {
	files := p.outputFiles(sourceDir)
	if p.ImportLib != "" {
		files = append(files, p.ImportLib)
	}
	for _, file := range files {
		info, err := os.Stat(file)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		if err != nil {
			return err
		}
		s[info.Size()] = append(s[info.Size()], installOutput{info, selected})
	}
	return nil
}

func (s InstallOutputs) excludes(info os.FileInfo) bool {
	declared := false
	for _, output := range s[info.Size()] {
		if os.SameFile(info, output.info) {
			if output.selected {
				return false
			}
			declared = true
		}
	}
	return declared
}

type InstalledFile struct {
	Unit        string
	Units       []string
	Package     string
	Target      string
	Source      string
	Destination string
}

func (i *ArtifactInstaller) InstalledFiles() []InstalledFile {
	return append([]InstalledFile{}, i.files...)
}

func (i *ArtifactInstaller) recordFile(pkg, target, source, destination string) {
	i.files = append(i.files, InstalledFile{Package: pkg, Target: target, Source: source, Destination: destination})
}

func copyArtifactAs(src, dest, label string, record func(string, string)) error {
	if err := fs.EnsureDir(filepath.Dir(dest)); err != nil {
		return err
	}
	vlog.Info("  INSTALL %s -> %s", label, dest)
	if err := CopyFile(src, dest); err != nil {
		return err
	}
	if record != nil {
		record(src, dest)
	}
	return nil
}

func copyArtifact(src, dest string, record func(string, string)) error {
	return copyArtifactAs(src, dest, filepath.Base(src), record)
}

func copyImportLibrary(implib, destDir string, record func(string, string)) error {
	if implib == "" {
		return nil
	}
	if _, err := os.Stat(implib); err != nil {
		return nil
	}
	dest, err := fs.ResolveInstallDestination(destDir, filepath.Base(implib))
	if err != nil {
		return err
	}
	return copyArtifact(implib, dest, record)
}

func NewArtifactInstaller(graph *BuildGraph, pkgDirs map[string]*api.PkgDirs, defaultPrefix string) *ArtifactInstaller {
	return &ArtifactInstaller{
		graph:         graph,
		pkgDirs:       pkgDirs,
		pkgInfo:       make(map[string]*PkgInstallInfo),
		defaultPrefix: defaultPrefix,
		installType:   "runtime",
		installed:     make(map[string]bool),
	}
}

func (i *ArtifactInstaller) SetClosure(closure TargetClosure) {
	i.closure = closure
}

func (i *ArtifactInstaller) SetInstallType(t string) {
	i.installType = t
}

func (i *ArtifactInstaller) SetPackageInfo(pkgName string, info *PkgInstallInfo) {
	i.pkgInfo[pkgName] = info
}

func (i *ArtifactInstaller) isSDK() bool {
	return i.installType == "sdk"
}

func (i *ArtifactInstaller) getEffectivePrefix(pkgInfo *PkgInstallInfo) string {
	if pkgInfo.PrefixSet {
		return pkgInfo.Prefix
	}
	return i.defaultPrefix
}

func (i *ArtifactInstaller) InstallAll(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	i.ctx = ctx
	closure := i.closure
	if closure.Active == nil {
		closure = i.graph.ActiveClosure(ClosureOptions{IncludeTests: false})
	}
	err := closure.ForEach(i.graph, func(node *BuildNode) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := i.installTarget(node); err != nil {
			return err
		}
		return i.installExtraItems(node)
	})
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		i.files = nil
		clear(i.installed)
	}
	return err
}

func (i *ArtifactInstaller) installTarget(node *BuildNode) error {
	pkgName := node.PkgName
	target := node.Target

	kind := target.Kind()
	if target.NoInstall() || target.IsTest() || kind == api.TargetObject {
		return nil
	}

	pkgInfo, ok := i.pkgInfo[pkgName]
	if !ok {
		return nil
	}
	placement, hasPlacement := pkgInfo.Placements[target.Name()]
	if !hasPlacement {
		// Only a target this build actually produced has a placement; anything
		// else (failed, filtered) has nothing to install.
		return nil
	}
	if placement.NoInstall || placement.IsTest {
		return nil
	}
	if _, err := i.packageDirs(pkgName); err != nil {
		return err
	}

	if kind == api.TargetVoid {
		return i.installVoidTarget(pkgName, target, pkgInfo, placement)
	}

	if placement.OutputPath == "" || placement.InstallName == "" {
		return nil
	}

	if !i.isSDK() && kind == api.TargetStatic {
		vlog.Info("  SKIP %s (static lib, use --install-type sdk)", targetFilename(kind, target.Name(), pkgInfo.TargetOS))
		return nil
	}

	prefix := i.getEffectivePrefix(pkgInfo)

	outputPath := i.getOutputPath(pkgName, placement)
	if _, err := os.Stat(outputPath); os.IsNotExist(err) {
		return nil
	}

	if pkgInfo.InstallFilter != nil {
		if !pkgInfo.InstallFilter(outputPath, true) {
			vlog.Info("  SKIP %s (filtered)", filepath.Base(outputPath))
			return nil
		}
	}

	if i.installed[outputPath] {
		return nil
	}

	record := func(source, destination string) {
		i.recordFile(pkgName, target.Name(), source, destination)
	}
	destPath, err := placement.resolveInstallDestination(prefix, placement.InstallName)
	if err != nil {
		return err
	}
	if err := copyArtifact(outputPath, destPath, record); err != nil {
		return fmt.Errorf("install library failed: %w", err)
	}
	implib := placement.ImportLib
	if err := copyImportLibrary(implib, filepath.Dir(destPath), record); err != nil {
		return fmt.Errorf("install import library failed: %w", err)
	}

	i.installed[outputPath] = true

	postOutputs := placement.PostLinkOutputs
	for _, outFile := range postOutputs {
		if err := i.ctx.Err(); err != nil {
			return err
		}
		if _, err := os.Stat(outFile); err != nil {
			if !os.IsNotExist(err) {
				return fmt.Errorf("install post-link output %s: %w", outFile, err)
			}
			continue
		}
		postDest, err := placement.resolveInstallDestination(prefix, filepath.Base(outFile))
		if err != nil {
			return err
		}
		if err := copyArtifact(outFile, postDest, record); err != nil {
			return fmt.Errorf("install post-link output failed: %w", err)
		}
	}

	return i.installPublicIncludes(node, pkgInfo, prefix)
}

func (i *ArtifactInstaller) installVoidTarget(pkgName string, target *api.Target, pkgInfo *PkgInstallInfo, placement ArtifactPlacement) error {
	outputs := placement.outputFiles(i.pkgDirs[pkgName].SourceDir)
	if len(outputs) == 0 {
		return nil
	}
	prefix := i.getEffectivePrefix(pkgInfo)
	record := func(source, destination string) {
		i.recordFile(pkgName, target.Name(), source, destination)
	}
	for _, outFile := range outputs {
		if err := i.ctx.Err(); err != nil {
			return err
		}
		if _, err := os.Stat(outFile); err != nil {
			if !os.IsNotExist(err) {
				return fmt.Errorf("install void output %s: %w", outFile, err)
			}
			continue
		}
		if pkgInfo.InstallFilter != nil {
			if !pkgInfo.InstallFilter(outFile, true) {
				vlog.Info("  SKIP %s (filtered)", filepath.Base(outFile))
				continue
			}
		}
		destPath, err := placement.resolveInstallDestination(prefix, filepath.Base(outFile))
		if err != nil {
			return err
		}
		dedupKey := outFile + "\x00" + destPath
		if i.installed[dedupKey] {
			continue
		}
		if err := copyArtifact(outFile, destPath, record); err != nil {
			return fmt.Errorf("install void output failed: %w", err)
		}
		i.installed[dedupKey] = true
	}
	return nil
}

func copyPublicIncludes(target *api.Target, baseDir, buildDir, includeDir string, record func(string, string)) error {
	for _, inc := range target.PublicIncludes() {
		srcPath := resolvePkgPath(baseDir, buildDir, inc)
		info, err := os.Stat(srcPath)
		if err != nil {
			if !os.IsNotExist(err) {
				return fmt.Errorf("stat public include %s: %w", srcPath, err)
			}
			continue
		}

		if info.IsDir() {
			rule := target.IncludeRule(inc)
			var filter CopyFilter
			if len(rule) > 0 {
				vlog.Info("  INSTALL DIR %s (match: %s) -> %s", inc, rule, includeDir)
				filter = func(path string, isDir bool) bool {
					if isDir {
						return true
					}
					return MatchPatterns(rule, filepath.Base(path))
				}
			} else {
				vlog.Info("  INSTALL DIR %s -> %s", inc, includeDir)
			}
			if err := copyDirWithFilter(srcPath, includeDir, includeDir, filter, record); err != nil {
				return fmt.Errorf("install headers failed: %w", err)
			}
		} else {
			rule := target.IncludeRule(inc)
			if len(rule) > 0 && !MatchPatterns(rule, filepath.Base(srcPath)) {
				continue
			}
			dest, err := fs.ResolveInstallDestination(includeDir, filepath.Base(srcPath))
			if err != nil {
				return err
			}
			if err := copyArtifact(srcPath, dest, record); err != nil {
				return fmt.Errorf("install header failed: %w", err)
			}
		}
	}

	return nil
}

func effectiveBuildDir(pkgInfo *PkgInstallInfo, dirs *api.PkgDirs) string {
	if pkgInfo.BuildDir != "" {
		return pkgInfo.BuildDir
	}
	if dirs != nil {
		return dirs.BuildDir
	}
	return ""
}

func (i *ArtifactInstaller) packageDirs(pkgName string) (*api.PkgDirs, error) {
	dirs := i.pkgDirs[pkgName]
	if dirs == nil || dirs.SourceDir == "" {
		return nil, fmt.Errorf("install %s: package directories are not resolved", pkgName)
	}
	return dirs, nil
}

func (i *ArtifactInstaller) installPublicIncludes(node *BuildNode, pkgInfo *PkgInstallInfo, prefix string) error {
	if !i.isSDK() {
		return nil
	}
	includeDir, err := fs.ResolveInstallDestination(prefix, "include")
	if err != nil {
		return err
	}
	dirs := i.pkgDirs[node.PkgName]
	return copyPublicIncludes(node.Target, dirs.SourceDir, effectiveBuildDir(pkgInfo, dirs), includeDir, func(source, destination string) {
		i.recordFile(node.PkgName, node.Target.Name(), source, destination)
	})
}

func (i *ArtifactInstaller) installExtraItems(node *BuildNode) error {
	pkgName := node.PkgName
	if i.installed["extra:"+pkgName] {
		return nil
	}
	pkgInfo, ok := i.pkgInfo[pkgName]
	if !ok {
		return nil
	}
	i.installed["extra:"+pkgName] = true
	pkgDirs, err := i.packageDirs(pkgName)
	if err != nil {
		return err
	}

	prefix := i.getEffectivePrefix(pkgInfo)
	pkgDir := pkgDirs.SourceDir
	buildDir := effectiveBuildDir(pkgInfo, pkgDirs)

	for _, item := range pkgInfo.InstallItems {
		if err := i.ctx.Err(); err != nil {
			return err
		}
		srcPath := resolvePkgPath(pkgDir, buildDir, item.Src)

		if pkgInfo.InstallFilter != nil {
			if !pkgInfo.InstallFilter(item.Src, false) {
				vlog.Info("  SKIP %s (filtered)", item.Src)
				continue
			}
		}

		info, err := os.Stat(srcPath)
		if os.IsNotExist(err) {
			vlog.Info("  SKIP %s (not found)", item.Src)
			continue
		}
		if err != nil {
			return fmt.Errorf("failed to stat %s: %w", srcPath, err)
		}

		if i.Outputs.excludes(info) {
			continue
		}
		name := ""
		if !info.IsDir() && filepath.Clean(item.Dest) == "." {
			name = filepath.Base(srcPath)
		}
		destPath, err := fs.ResolveInstallDestination(prefix, item.Dest, name)
		if err != nil {
			return fmt.Errorf("AddInstalls: %w", err)
		}
		if info.IsDir() {
			vlog.Info("  INSTALL DIR %s -> %s", item.Src, destPath)
			var statErr error
			filter := func(path string, isDir bool) bool {
				if statErr != nil || (pkgInfo.InstallFilter != nil && !pkgInfo.InstallFilter(path, isDir)) {
					return false
				}
				if len(i.Outputs) == 0 || isDir {
					return true
				}
				var file os.FileInfo
				file, statErr = os.Stat(path)
				return statErr == nil && !i.Outputs.excludes(file)
			}
			if err := copyDirWithFilter(srcPath, destPath, prefix, filter, func(source, destination string) { i.recordFile(pkgName, "", source, destination) }); err != nil {
				return err
			}
			if statErr != nil {
				return statErr
			}
		} else {
			if err := copyArtifactAs(srcPath, destPath, item.Src, func(source, destination string) {
				i.recordFile(pkgName, "", source, destination)
			}); err != nil {
				return err
			}
		}
	}

	return nil
}

func (i *ArtifactInstaller) getOutputPath(pkgName string, placement ArtifactPlacement) string {
	return resolveWorkPath(i.pkgDirs[pkgName].SourceDir, placement.OutputPath)
}
