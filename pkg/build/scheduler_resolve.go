package build

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/internal/glob"
	"github.com/spock2300/vmake/pkg/api"
	vlog "github.com/spock2300/vmake/pkg/log"
)

func resolveProvidedLib(installDir, lib string) (artifact, ldflag string) {
	if installDir == "" {
		return "", "-l" + lib
	}
	archivePath := filepath.Join(fs.DetectLibDir(installDir), "lib"+lib+".a")
	if fs.FileExists(archivePath) {
		return archivePath, ""
	}
	return "", "-l" + lib
}

func (s *Scheduler) isHostPkg(pkgName string) bool {
	return s.packages[pkgName].Host
}

func (s *Scheduler) isCrossTargetToHostEdge(fromPkg, toPkg string) bool {
	return !s.isHostPkg(fromPkg) && s.isHostPkg(toPkg)
}

func appendUnique(dst *[]string, seen map[string]bool, value string) {
	if value != "" && !seen[value] {
		seen[value] = true
		*dst = append(*dst, value)
	}
}

func (s *Scheduler) collectDepArtifacts(node *BuildNode) (*depResolveResult, error) {
	compileSurf, err := s.graph.compileSurface(node.FullName)
	if err != nil {
		return nil, err
	}
	linkSurf, err := s.graph.linkSurface(node.FullName)
	if err != nil {
		return nil, err
	}

	result := &depResolveResult{}
	seenArtifacts := make(map[string]bool)
	seenVoidLdFlags := make(map[string]bool)
	seenObjects := make(map[string]bool)

	for _, depNode := range compileSurf.Transitive {
		if s.isCrossTargetToHostEdge(node.PkgName, depNode.PkgName) {
			continue
		}
		depPkg := s.pkgInfo(depNode.PkgName)
		if depPkg != nil {
			if err := s.ensurePackageGenerated(depNode.PkgName); err != nil {
				return nil, err
			}
			placement, err := s.placementFor(depNode, depPkg)
			if err != nil {
				return nil, err
			}
			if len(depNode.Target.PublicIncludes()) > 0 {
				for _, pubInc := range depNode.Target.PublicIncludes() {
					result.includes = append(result.includes, depPkg.ResolvePath(pubInc))
				}
			} else if placement.StagedIncludeDir() != "" {
				result.includes = append(result.includes, placement.StagedIncludeDir())
			}
		}
		result.defines = append(result.defines, depNode.Target.PublicDefines()...)
		result.cflags = append(result.cflags, depNode.Target.PublicCFlags()...)
		result.cxxflags = append(result.cxxflags, depNode.Target.PublicCxxFlags()...)
	}

	for _, depNode := range linkSurf.LinkFlagDeps {
		if s.isCrossTargetToHostEdge(node.PkgName, depNode.PkgName) {
			continue
		}
		result.ldflags = append(result.ldflags, depNode.Target.PublicLdFlags()...)
		result.links = append(result.links, depNode.Target.PublicLinks()...)
	}

	addProvidedLib := func(installDir, lib string, allowFlag bool) {
		artifact, ldflag := resolveProvidedLib(installDir, lib)
		if artifact != "" {
			appendUnique(&result.artifacts, seenArtifacts, artifact)
		} else if allowFlag {
			appendUnique(&result.voidLdFlags, seenVoidLdFlags, ldflag)
		}
	}
	depOutputPath := func(depNode *BuildNode, depPkg *PkgInfo) (string, error) {
		if err := s.ensurePackageGenerated(depNode.PkgName); err != nil {
			return "", err
		}
		depPlacement, err := s.placementFor(depNode, depPkg)
		if err != nil {
			return "", err
		}
		if depPkg.StagingDir != "" && depPkg.BuildDir == "" {
			if depPlacement.ImportLib != "" {
				return depPlacement.StagedImportLibPath(), nil
			}
			return depPlacement.StagedLibPath(), nil
		}
		if depPlacement.ImportLib != "" {
			return depPlacement.ImportLibPath(), nil
		}
		return depPlacement.OutputPath, nil
	}

	for _, ld := range linkSurf.DirectLinkDeps {
		depNode := ld.Node
		if s.isCrossTargetToHostEdge(node.PkgName, depNode.PkgName) {
			continue
		}
		depPkg := s.pkgInfo(depNode.PkgName)
		if depPkg == nil {
			continue
		}
		depOutput, err := depOutputPath(depNode, depPkg)
		if err != nil {
			return nil, err
		}
		if depNode.Target.Kind() == api.TargetVoid {
			if depPkg.StagingDir != "" {
				if libs := depNode.Target.ProvidedLibs(); len(libs) > 0 {
					for _, lib := range libs {
						addProvidedLib(depPkg.StagingDir, lib, true)
					}
				} else {
					addProvidedLib(depPkg.StagingDir, depNode.Target.Name(), false)
				}
			}
			continue
		}
		if !ld.Linkable {
			continue
		}
		if !fs.FileExists(depOutput) {
			return nil, fmt.Errorf("dependency artifact missing: %s (was the dependency target %s built?)", depOutput, depNode.FullName)
		}
		appendUnique(&result.artifacts, seenArtifacts, depOutput)
		for _, lib := range depNode.Target.ProvidedLibs() {
			if lib != depNode.Target.Name() {
				addProvidedLib(depPkg.StagingDir, lib, true)
			}
		}
	}

	for _, objNode := range linkSurf.ObjectInputs {
		if s.isCrossTargetToHostEdge(node.PkgName, objNode.PkgName) {
			continue
		}
		depPkg := s.pkgInfo(objNode.PkgName)
		if depPkg == nil {
			return nil, fmt.Errorf("object input %s has no build dirs registered", objNode.FullName)
		}
		depOutput, err := depOutputPath(objNode, depPkg)
		if err != nil {
			return nil, err
		}
		if !fs.FileExists(depOutput) {
			return nil, fmt.Errorf("object input artifact missing: %s (was the object target %s built?)", depOutput, objNode.FullName)
		}
		appendUnique(&result.objectInputs, seenObjects, depOutput)
	}

	return result, nil
}

func (s *Scheduler) resolveTarget(node *BuildNode) (*ResolvedTarget, error) {
	pkgInfo, err := s.pkgInfoOf(node.PkgName)
	if err != nil {
		return nil, err
	}
	buildDir := pkgInfo.EffectiveBuildDir()

	prof := s.profileFor(node.PkgName)
	spec := s.packages[node.PkgName]

	axesFlags, axesDefines := api.BuildAxesFlags(prof.axes)
	visibilityCFlags, visibilityCxxFlags := api.BindVisibilityFlags(spec.DefaultVisibilityHidden)

	resolved := &ResolvedTarget{
		Node:        node,
		AllDefines:  append([]string{}, node.Target.Defines()...),
		AllCFlags:   append(visibilityCFlags, node.Target.CFlags()...),
		AllCxxFlags: append(visibilityCxxFlags, node.Target.CxxFlags()...),
		AllLdFlags:  append([]string{}, node.Target.LdFlags()...),
		AllLinks:    append([]string{}, node.Target.Links()...),
	}

	resolved.AllCFlags = append(resolved.AllCFlags, axesFlags...)
	resolved.AllCFlags = append(resolved.AllCFlags, prof.globalFlags[0]...)
	resolved.AllCxxFlags = append(resolved.AllCxxFlags, axesFlags...)
	resolved.AllCxxFlags = append(resolved.AllCxxFlags, prof.globalFlags[1]...)
	resolved.AllDefines = append(resolved.AllDefines, axesDefines...)
	resolved.AllLdFlags = append(resolved.AllLdFlags, prof.globalFlags[2]...)
	resolved.AllLinks = append(resolved.AllLinks, prof.globalFlags[3]...)

	for _, inc := range node.Target.Includes() {
		resolved.AllIncludes = append(resolved.AllIncludes, expandBuildDirToken(buildDir, inc))
	}

	for _, pubInc := range node.Target.PublicIncludes() {
		resolved.AllIncludes = append(resolved.AllIncludes, expandBuildDirToken(buildDir, pubInc))
	}

	deps, err := s.collectDepArtifacts(node)
	if err != nil {
		return nil, err
	}
	resolved.AllIncludes = append(resolved.AllIncludes, deps.includes...)
	resolved.AllDefines = append(resolved.AllDefines, node.Target.PublicDefines()...)
	resolved.AllDefines = append(resolved.AllDefines, deps.defines...)
	resolved.AllCFlags = append(resolved.AllCFlags, node.Target.PublicCFlags()...)
	resolved.AllCFlags = append(resolved.AllCFlags, deps.cflags...)
	resolved.AllCxxFlags = append(resolved.AllCxxFlags, node.Target.PublicCxxFlags()...)
	resolved.AllCxxFlags = append(resolved.AllCxxFlags, deps.cxxflags...)
	resolved.AllLdFlags = append(resolved.AllLdFlags, node.Target.PublicLdFlags()...)
	resolved.AllLdFlags = append(resolved.AllLdFlags, deps.ldflags...)
	resolved.AllLinks = append(resolved.AllLinks, node.Target.PublicLinks()...)
	resolved.AllLinks = append(resolved.AllLinks, deps.links...)
	resolved.DepArtifacts = deps.artifacts
	resolved.ObjectInputs = deps.objectInputs
	s.auditorFor().populateHeaderBoundaries(node, resolved)
	if err := s.auditorFor().checkTargetDeclaredPaths(resolved, pkgInfo.RecipeDir, buildDir); err != nil {
		return nil, err
	}

	s.checkLibDependencies(resolved)

	resolved.AllLdFlags = append(resolved.AllLdFlags, deps.voidLdFlags...)

	bctx := spec.BuildCtx
	resolved.SourceFiles, err = targetSourceFiles(node.Target, pkgInfo)
	if err != nil {
		return nil, err
	}

	placement, err := s.placementFor(node, pkgInfo)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(placement.OutputPath) {
		return nil, fmt.Errorf("%s: target %s has no absolute build directory (%q)", node.FullName, node.Target.Name(), pkgInfo.BuildDir)
	}
	resolved.OutputPath = placement.OutputPath

	genRules := api.BindTargetGenRules(node.Target)
	needGenerated := len(genRules) > 0 || (bctx != nil && api.BindBuildContextGenConfigHeader(bctx))
	if needGenerated {
		generatedDir := pkgInfo.GeneratedDir()
		resolved.AllIncludes = append(resolved.AllIncludes, generatedDir)
	}

	if vs := node.Target.VersionScript(); vs != "" {
		kind := node.Target.Kind()
		if kind != api.TargetShared && kind != api.TargetBinary {
			return nil, fmt.Errorf("SetVersionScript(%q): only valid on TargetShared/TargetBinary, got %q", vs, kind)
		}
		resolved.VersionScript = pkgInfo.ResolvePath(vs)
	}

	if node.Target.Kind() == api.TargetBinary {
		linkerScript := node.Target.LinkerScript()
		if linkerScript != "" {
			linkerScript = pkgInfo.ResolvePath(linkerScript)
			info, err := os.Stat(linkerScript)
			if err != nil {
				return nil, fmt.Errorf("linker script %s: %w", linkerScript, err)
			} else if !info.Mode().IsRegular() {
				return nil, fmt.Errorf("linker script %s is not a regular file", linkerScript)
			}
		}
		resolved.LinkerScript = linkerScript
	}

	if el := node.Target.ExcludeLibs(); len(el) > 0 {
		resolved.ExcludeLibs = append([]string{}, el...)
	}
	resolved.SymbolBinding = node.Target.SymbolBinding()

	resolved.AllIncludes = unique(resolved.AllIncludes)
	resolved.PrefixMaps = s.targetPrefixMaps(resolved, pkgInfo, spec)
	resolved.Placement = placement

	return resolved, nil
}

func (s *Scheduler) targetPrefixMaps(resolved *ResolvedTarget, pkgInfo *PkgInfo, spec PackageSpec) []string {
	workDir := pkgInfo.RecipeDir
	dirs := []string{
		s.rootDir,
		spec.WorkspaceDir,
		workDir,
		spec.SourceDir,
		resolveWorkPath(workDir, pkgInfo.EffectiveBuildDir()),
		pkgInfo.StagingDir,
	}
	cleanRoot := ""
	if s.rootDir != "" {
		cleanRoot = filepath.Clean(s.rootDir)
	}
	var externalIncludes []string
	for _, inc := range resolved.AllIncludes {
		absInc := filepath.Clean(resolveWorkPath(workDir, inc))
		if cleanRoot == "" || !hasPathPrefix(absInc, cleanRoot) {
			externalIncludes = append(externalIncludes, absInc)
		}
	}
	if len(externalIncludes) > 0 {
		for depPkgName := range resolved.DeclaredDepPkgs {
			depSpec := s.packages[depPkgName]
			candidates := []string{depSpec.WorkspaceDir, depSpec.SourceDir}
			if depInfo := s.pkgInfo(depPkgName); depInfo != nil {
				candidates = append(candidates, depInfo.RecipeDir, resolveWorkPath(depInfo.RecipeDir, depInfo.EffectiveBuildDir()), depInfo.StagingDir)
			}
			for _, cand := range candidates {
				if cand == "" {
					continue
				}
				cleanCand := filepath.Clean(cand)
				if cleanRoot != "" && hasPathPrefix(cleanCand, cleanRoot) {
					continue
				}
				for _, inc := range externalIncludes {
					if hasPathPrefix(inc, cleanCand) {
						dirs = append(dirs, cleanCand)
						break
					}
				}
			}
		}
	}
	return compilePrefixMapsFor(runtime.GOOS, dirs...)
}

func matchTargetSourceFiles(target *api.Target, sourceDir, buildDir string, ignoreErrors bool) ([]string, error) {
	var sources []string
	absSourceDir := sourceDir
	if abs, err := filepath.Abs(sourceDir); err == nil {
		absSourceDir = filepath.Clean(abs)
	}
	var excludes []string
	for _, rawExcl := range api.BindTargetExcludedFiles(target) {
		if buildDir == "" && strings.HasPrefix(rawExcl, api.BindBuildDirToken()) {
			continue
		}
		excl := rawExcl
		if buildDir != "" {
			excl = expandBuildDirToken(buildDir, rawExcl)
		}
		excludes = append(excludes, excl)
	}
	for _, rawPattern := range target.Files() {
		if buildDir == "" && strings.HasPrefix(rawPattern, api.BindBuildDirToken()) {
			continue
		}
		pattern := rawPattern
		if buildDir != "" {
			pattern = expandBuildDirToken(buildDir, rawPattern)
		}
		files, err := glob.Match(pattern, sourceDir)
		if err != nil {
			if ignoreErrors {
				continue
			}
			return nil, err
		}
		for _, f := range files {
			if !matchesExcludedFile(absSourceDir, f, excludes) {
				sources = append(sources, f)
			}
		}
	}
	return unique(sources), nil
}

func targetSourceFiles(target *api.Target, info *PkgInfo) ([]string, error) {
	return matchTargetSourceFiles(target, info.RecipeDir, info.EffectiveBuildDir(), false)
}

func targetFilename(kind api.TargetKind, name, targetOS string) string {
	return api.TargetFilename(kind, name, targetOS)
}

func (s *Scheduler) targetOS(pkgName string) string {
	if spec, ok := s.packages[pkgName]; ok && spec.Platform.OS != "" {
		return spec.Platform.OS
	}
	if prof := s.profileFor(pkgName); prof != nil && prof.platform.OS != "" {
		return prof.platform.OS
	}
	return api.Platform{}.OSOrHost()
}

func objectPath(target, src, workDir string) (string, error) {
	return objectPathForPackage(target, src, workDir, "", "")
}

func objectPathForPackage(target, src, workDir, srcCodeDir, buildDir string) (string, error) {
	root, err := filepath.Abs(workDir)
	if err != nil {
		return "", err
	}
	cleanRoot := filepath.Clean(root)
	cleanSrc := filepath.Clean(resolveWorkPath(cleanRoot, src))

	var key string
	var baseName string
	switch {
	case hasPathPrefix(cleanSrc, cleanRoot):
		rel, err := filepath.Rel(cleanRoot, cleanSrc)
		if err != nil {
			return "", fmt.Errorf("object source path %s: %w", src, err)
		}
		key = filepath.ToSlash(rel)
		baseName = filepath.Base(rel)
	case srcCodeDir != "":
		if absCode, err := filepath.Abs(srcCodeDir); err == nil {
			cleanCode := filepath.Clean(absCode)
			if hasPathPrefix(cleanSrc, cleanCode) {
				if rel, err := filepath.Rel(cleanCode, cleanSrc); err == nil {
					key = "$src/" + filepath.ToSlash(rel)
					baseName = filepath.Base(rel)
				}
			}
		}
	}
	if key == "" && buildDir != "" {
		if absBuild, err := filepath.Abs(resolveWorkPath(cleanRoot, buildDir)); err == nil {
			cleanBuild := filepath.Clean(absBuild)
			if hasPathPrefix(cleanSrc, cleanBuild) {
				if rel, err := filepath.Rel(cleanBuild, cleanSrc); err == nil {
					key = "$build/" + filepath.ToSlash(rel)
					baseName = filepath.Base(rel)
				}
			}
		}
	}
	if key == "" {
		rel, err := filepath.Rel(cleanRoot, cleanSrc)
		if err != nil {
			key = "$abs/" + filepath.ToSlash(cleanSrc)
			baseName = filepath.Base(cleanSrc)
		} else {
			key = filepath.ToSlash(rel)
			baseName = filepath.Base(rel)
		}
	}

	hash := sha256.Sum256([]byte(target + "\x00" + key))
	name := strings.TrimSuffix(baseName, filepath.Ext(baseName)) + ".o"
	return filepath.Join(subdirObjects, shortDigestDir(hex.EncodeToString(hash[:])), name), nil
}

func (s *Scheduler) checkLibDependencies(resolved *ResolvedTarget) {
	kind := resolved.Node.Target.Kind()
	if kind != api.TargetStatic && kind != api.TargetObject {
		return
	}
	for _, artifact := range resolved.DepArtifacts {
		if isLibraryArtifact(artifact) {
			vlog.Verbose("  NOTE %s: library dependency %s provides build ordering/includes only; it is not merged into the %s output", resolved.Node.FullName, filepath.Base(artifact), kind)
		}
	}
}

func matchesExcludedFile(absSourceDir, candidate string, patterns []string) bool {
	if len(patterns) == 0 {
		return false
	}
	var absCandidate string
	for _, p := range patterns {
		if glob.MatchPath(p, candidate) {
			return true
		}
		isAbs := filepath.IsAbs(filepath.FromSlash(p)) || strings.HasPrefix(filepath.ToSlash(p), "/")
		if !isAbs {
			continue
		}
		if absCandidate == "" {
			absCandidate = filepath.ToSlash(filepath.Clean(resolveWorkPath(absSourceDir, candidate)))
		}
		if glob.MatchPath(filepath.ToSlash(p), absCandidate) {
			return true
		}
	}
	return false
}

func matchesAny(path string, patterns []string) bool {
	for _, p := range patterns {
		if glob.MatchPath(p, path) {
			return true
		}
	}
	return false
}

func (s *Scheduler) generateConfigHeader(pkgName string, bctx *api.BuildContext, generatedDir string) error {
	var sets []api.BindImportedOptionSet
	curContainer := ""
	if s.graph != nil {
		curContainer = s.graph.PkgMeta[pkgName].Container
	}
	for _, depName := range api.BindBuildContextImportConfigs(bctx) {
		if depCtx := s.packages[depName].BuildCtx; depCtx != nil {
			cross := false
			if s.graph != nil {
				cross = s.graph.PkgMeta[depName].Container != curContainer
			}
			depOpts, depVals := api.BindBuildContextConfig(depCtx)
			sets = append(sets, api.BindImportedOptionSet{
				Options:        depOpts,
				Values:         depVals,
				CrossContainer: cross,
			})
		}
	}
	localOpts, localVals := api.BindBuildContextConfig(bctx)
	mergedOpts, mergedVals := api.BindMergeImportedOptionSets(
		localOpts,
		localVals,
		sets,
	)
	content, err := api.BindConfigHeader(mergedOpts, mergedVals)
	if err != nil {
		return fmt.Errorf("generate autoconf.h: %w", err)
	}
	return api.WriteConfigHeader(generatedDir, content)
}
