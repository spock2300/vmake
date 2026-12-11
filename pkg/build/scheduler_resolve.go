package build

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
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

func isGroupingVoidTarget(t *api.Target) bool {
	if t == nil || t.Kind() != api.TargetVoid {
		return false
	}
	return t.BuildFunc() == nil &&
		len(t.Outputs()) == 0 &&
		len(t.ProvidedLibs()) == 0
}

func appendUnique(dst *[]string, seen map[string]bool, value string) {
	if value != "" && !seen[value] {
		seen[value] = true
		*dst = append(*dst, value)
	}
}

func (s *Scheduler) collectDepArtifacts(node *BuildNode) (*depResolveResult, error) {
	result := &depResolveResult{}
	visitedPublic := map[string]bool{node.FullName: true}
	visitedLink := map[string]bool{node.FullName: true}
	seenArtifacts := make(map[string]bool)
	seenVoidLdFlags := make(map[string]bool)
	var transQueue []string

	collectPublicAttrs := func(depNode *BuildNode, depPkg *PkgInfo) {
		if len(depNode.Target.PublicIncludes()) > 0 {
			for _, pubInc := range depNode.Target.PublicIncludes() {
				result.includes = append(result.includes, depPkg.ResolvePath(pubInc))
			}
		} else if placement, err := PlacementFor(depNode.Target, depPkg, s.targetOS(depNode.PkgName)); err == nil && placement.StagedIncludeDir() != "" {
			result.includes = append(result.includes, placement.StagedIncludeDir())
		}
		result.defines = append(result.defines, depNode.Target.PublicDefines()...)
		result.cflags = append(result.cflags, depNode.Target.PublicCFlags()...)
		result.cxxflags = append(result.cxxflags, depNode.Target.PublicCxxFlags()...)
		result.ldflags = append(result.ldflags, depNode.Target.PublicLdFlags()...)
		result.links = append(result.links, depNode.Target.PublicLinks()...)
	}

	walk := s.policyWalk(artifactWalkPolicy, visitedLink)
	var collectLinkDep func(depName string) error
	collectLinkDep = func(depName string) error {
		step, err := walk.step(depName, node.PkgName, node.Target.Kind())
		if err != nil {
			return fmt.Errorf("dependency not found: %s", depName)
		}
		if step.Skip {
			return nil
		}
		depNode := step.Dep

		if !visitedPublic[depName] {
			visitedPublic[depName] = true
			transQueue = append(transQueue, depNode.Deps...)
			if depPkg := s.pkgInfo(depNode.PkgName); depPkg != nil {
				if err := s.ensurePackageGenerated(depNode.PkgName); err != nil {
					return err
				}
				collectPublicAttrs(depNode, depPkg)
			}
		}

		if step.Grouping {
			if !depNode.Target.IsLinkable() {
				return nil
			}
			for _, child := range depNode.Deps {
				if err := collectLinkDep(child); err != nil {
					return err
				}
			}
			return nil
		}

		depPkg := s.pkgInfo(depNode.PkgName)
		if depPkg == nil {
			return nil
		}

		if depNode.Target.Kind() == api.TargetVoid && depPkg.InstallDir != "" {
			if len(depNode.Target.ProvidedLibs()) > 0 {
				for _, lib := range depNode.Target.ProvidedLibs() {
					artifact, ldflag := resolveProvidedLib(depPkg.InstallDir, lib)
					if artifact != "" {
						appendUnique(&result.artifacts, seenArtifacts, artifact)
					} else {
						appendUnique(&result.voidLdFlags, seenVoidLdFlags, ldflag)
					}
				}
			} else if artifact, _ := resolveProvidedLib(depPkg.InstallDir, depNode.Target.Name()); artifact != "" {
				appendUnique(&result.artifacts, seenArtifacts, artifact)
			}
		} else if depNode.Target.Kind() != api.TargetVoid {
			depPlacement, err := PlacementFor(depNode.Target, depPkg, s.targetOS(depNode.PkgName))
			if err != nil {
				return err
			}
			depOutput := depPlacement.OutputPath
			if depPkg.InstallDir != "" && depPkg.BuildDir == "" {
				depOutput = depPlacement.StagedLibPath()
				if depPlacement.ImportLib != "" {
					depOutput = depPlacement.StagedImportLibPath()
				}
			} else if depPlacement.ImportLib != "" {
				depOutput = depPlacement.ImportLibPath()
			}
			if !fs.FileExists(depOutput) {
				return fmt.Errorf("dependency artifact missing: %s (was the dependency target %s built?)", depOutput, depName)
			}
			if depNode.Target.IsLinkable() {
				appendUnique(&result.artifacts, seenArtifacts, depOutput)

				for _, lib := range depNode.Target.ProvidedLibs() {
					if lib == depNode.Target.Name() {
						continue
					}
					artifact, ldflag := resolveProvidedLib(depPkg.InstallDir, lib)
					if artifact != "" {
						appendUnique(&result.artifacts, seenArtifacts, artifact)
					} else {
						appendUnique(&result.voidLdFlags, seenVoidLdFlags, ldflag)
					}
				}
			}
		}
		return nil
	}

	for _, depName := range node.Deps {
		if err := collectLinkDep(depName); err != nil {
			return nil, err
		}
	}

	for i := 0; i < len(transQueue); i++ {
		transName := transQueue[i]
		if visitedPublic[transName] {
			continue
		}
		visitedPublic[transName] = true
		transNode, err := s.graph.GetNode(transName)
		if err != nil {
			return nil, fmt.Errorf("dependency not found: %s", transName)
		}
		if s.isCrossTargetToHostEdge(node.PkgName, transNode.PkgName) {
			continue
		}
		transQueue = append(transQueue, transNode.Deps...)
		transPkg := s.pkgInfo(transNode.PkgName)
		if transPkg == nil {
			continue
		}
		if err := s.ensurePackageGenerated(transNode.PkgName); err != nil {
			return nil, err
		}
		collectPublicAttrs(transNode, transPkg)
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
	s.auditorFor().populateHeaderBoundaries(node, resolved)
	if err := s.auditorFor().checkTargetDeclaredPaths(resolved, pkgInfo.SourceDir, buildDir); err != nil {
		return nil, err
	}

	s.checkLibDependencies(resolved)

	resolved.AllLdFlags = append(resolved.AllLdFlags, deps.voidLdFlags...)

	bctx := spec.BuildCtx
	resolved.SourceFiles, err = targetSourceFiles(node.Target, pkgInfo)
	if err != nil {
		return nil, err
	}

	placement, err := PlacementFor(node.Target, pkgInfo, s.targetOS(node.PkgName))
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(placement.OutputPath) {
		return nil, fmt.Errorf("%s: target %s has no absolute build directory (%q)", node.FullName, node.Target.Name(), pkgInfo.BuildDir)
	}
	resolved.OutputPath = placement.OutputPath

	genRules := node.Target.GenRules()
	needGenerated := len(genRules) > 0 || (bctx != nil && bctx.GenConfigHeader())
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
		}
		if linkerScript == "" && node.Target.UseDepLinkerScript() {
			var err error
			linkerScript, err = s.resolveDependencyLinkerScript(node)
			if err != nil {
				return nil, err
			}
		}
		if node.Target.UseDepLinkerScript() && linkerScript == "" {
			return nil, fmt.Errorf("%s: no dependency provides a linker script", node.FullName)
		}
		if linkerScript != "" {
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
	resolved.Placement = placement

	return resolved, nil
}

func targetSourceFiles(target *api.Target, info *PkgInfo) ([]string, error) {
	var sources []string
	excludes := target.ExcludedFiles()
	sourceDir := info.SourceDir
	buildDir := info.EffectiveBuildDir()
	for _, rawPattern := range target.Files() {
		pattern := expandBuildDirToken(buildDir, rawPattern)
		files, err := glob.Match(pattern, sourceDir)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if !matchesAny(f, excludes) {
				sources = append(sources, f)
			}
		}
	}
	return unique(sources), nil
}

func (s *Scheduler) resolveDependencyLinkerScript(node *BuildNode) (string, error) {
	resolvePkgScript := func(pkgName string) (string, bool, error) {
		spec := s.packages[pkgName]
		script := spec.LinkerScript
		if script == "" {
			return "", false, nil
		}
		if err := s.ensurePackageGenerated(pkgName); err != nil {
			return "", false, err
		}
		if spec.Info != nil {
			return spec.Info.ResolvePath(script), true, nil
		}
		return script, true, nil
	}

	if path, ok, err := resolvePkgScript(node.PkgName); err != nil {
		return "", err
	} else if ok {
		return path, nil
	}

	type levelState struct {
		targets []string
		pkgs    []string
	}
	seenTargets := map[string]bool{node.FullName: true}
	seenPkgs := map[string]bool{node.PkgName: true}

	addFromNode := func(n *BuildNode, next *levelState) {
		hasStructured := len(n.DirectDeps) > 0 || (n.Target != nil && (n.Target.UsesRequires() || len(n.Target.Deps()) > 0))
		directTargets := n.DirectDeps
		if !hasStructured {
			directTargets = n.Deps
		}
		for _, tName := range directTargets {
			if tName == "" {
				continue
			}
			if !seenTargets[tName] {
				seenTargets[tName] = true
				next.targets = append(next.targets, tName)
			}
			pkgName := ParseDependencyRef(tName).Package
			if pkgName != "" && !seenPkgs[pkgName] {
				seenPkgs[pkgName] = true
				next.pkgs = append(next.pkgs, pkgName)
			}
		}
		if n.Target != nil && s.graph != nil {
			if n.Target.UsesRequires() {
				for _, depPkg := range s.graph.PkgMeta[n.PkgName].Deps {
					if depPkg != "" && !seenPkgs[depPkg] {
						seenPkgs[depPkg] = true
						next.pkgs = append(next.pkgs, depPkg)
					}
				}
			}
			for _, rawDep := range n.Target.Deps() {
				ref := ParseDependencyRef(rawDep)
				if (!ref.HasTarget && !ref.IsPackagePath()) || (ref.HasTarget && ref.Package == "") {
					continue
				}
				depPkg := canonicalizeBuildPkgRef(s.graph.PkgMeta, n.PkgName, ref.Package)
				if depPkg != "" && depPkg != n.PkgName {
					if _, ok := s.graph.PkgMeta[depPkg]; ok && !seenPkgs[depPkg] {
						seenPkgs[depPkg] = true
						next.pkgs = append(next.pkgs, depPkg)
					}
				}
			}
		}
	}

	var cur levelState
	addFromNode(node, &cur)

	for depth := 1; len(cur.targets) > 0 || len(cur.pkgs) > 0; depth++ {
		byPath := make(map[string][]string)
		var pathOrder []string
		for _, pkgName := range cur.pkgs {
			path, ok, err := resolvePkgScript(pkgName)
			if err != nil {
				return "", err
			}
			if !ok {
				continue
			}
			if _, exists := byPath[path]; !exists {
				pathOrder = append(pathOrder, path)
			}
			byPath[path] = append(byPath[path], pkgName)
		}
		if len(pathOrder) > 1 {
			var providers []string
			for _, p := range pathOrder {
				for _, pkgName := range byPath[p] {
					providers = append(providers, fmt.Sprintf("%s (%s)", pkgName, p))
				}
			}
			sort.Strings(providers)
			return "", fmt.Errorf("%s: ambiguous ProvidedLinkerScript at dependency depth %d: %s", node.FullName, depth, strings.Join(providers, ", "))
		}
		if len(pathOrder) == 1 {
			return pathOrder[0], nil
		}

		var next levelState
		for _, tName := range cur.targets {
			if depNode, err := s.graph.GetNode(tName); err == nil {
				addFromNode(depNode, &next)
			}
		}
		for _, pkgName := range cur.pkgs {
			if s.graph != nil {
				for _, depPkg := range s.graph.PkgMeta[pkgName].Deps {
					if depPkg != "" && !seenPkgs[depPkg] {
						seenPkgs[depPkg] = true
						next.pkgs = append(next.pkgs, depPkg)
					}
				}
			}
		}
		cur = next
	}

	return "", nil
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
	root, err := filepath.Abs(workDir)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, resolveWorkPath(root, src))
	if err != nil {
		return "", fmt.Errorf("object source path %s: %w", src, err)
	}
	hash := sha256.Sum256([]byte(target + "\x00" + filepath.ToSlash(rel)))
	name := strings.TrimSuffix(filepath.Base(rel), filepath.Ext(rel)) + ".o"
	return filepath.Join(subdirObjects, digestDir(hex.EncodeToString(hash[:])), name), nil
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
	for _, depName := range bctx.ImportConfigs() {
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
	content := api.ConfigToHeader(mergedOpts, mergedVals)
	return api.WriteConfigHeader(generatedDir, content)
}
