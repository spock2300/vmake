package buildscript

import (
	"cmp"
	"fmt"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/traefik/yaegi/stdlib"

	internalfs "github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/internal/gosrc"
	"github.com/spock2300/vmake/pkg/api"
)

var stdlibImportSet = sync.OnceValue(func() map[string]bool {
	m := make(map[string]bool, len(stdlib.Symbols)+2)
	m["os/exec"] = true
	m["github.com/spock2300/vmake/pkg/api"] = true
	for key := range stdlib.Symbols {
		m[stripYaegiSymbolPkgName(key)] = true
	}
	return m
})

func isBuiltinOrStdlibImport(importPath string) bool {
	return stdlibImportSet()[importPath]
}

func stripYaegiSymbolPkgName(symKey string) string {
	idx := strings.LastIndex(symKey, "/")
	if idx <= 0 {
		return symKey
	}
	return symKey[:idx]
}

type cachedDirScan struct {
	files         []string
	imports       []string
	helperChecked bool
	hasMainPkg    bool
	baseNames     []string
}

func scanDirCached(dir string, cache map[string]*cachedDirScan) (*cachedDirScan, error) {
	cleanDir := filepath.Clean(dir)
	if cache != nil {
		if entry, ok := cache[cleanDir]; ok {
			return entry, nil
		}
	}
	files, err := gosrc.ListGoFiles(dir)
	if err != nil {
		return nil, err
	}
	imports, err := scanFilesImports(files)
	if err != nil {
		return nil, err
	}
	entry := &cachedDirScan{
		files:   files,
		imports: imports,
	}
	if cache != nil {
		cache[cleanDir] = entry
	}
	return entry, nil
}

// ScanDirImports returns sorted unique non-stdlib, non-VMake-builtin import
// paths referenced by the host-platform Go files in dir.
func ScanDirImports(dir string) ([]string, error) {
	entry, err := scanDirCached(dir, nil)
	if err != nil {
		return nil, err
	}
	return slices.Clone(entry.imports), nil
}

func scanFilesImports(files []string) ([]string, error) {
	seen := make(map[string]bool)
	var out []string
	fset := token.NewFileSet()
	for _, f := range files {
		parsed, err := parser.ParseFile(fset, f, nil, parser.ImportsOnly)
		if err != nil {
			return nil, fmt.Errorf("parse imports in %s: %w", f, err)
		}
		for _, imp := range parsed.Imports {
			pathVal, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return nil, fmt.Errorf("unquote import %s in %s: %w", imp.Path.Value, f, err)
			}
			if pathVal == "github.com/spock2300/vmake/pkg/toolchain" {
				return nil, fmt.Errorf("import %q in %s was removed from build scripts in VMake 2.0; use ctx.ToolchainName(), act.CC(), or act.ToolPrefix()", pathVal, f)
			}
			if err := gosrc.CheckScriptImport(fset.Position(imp.Pos()), pathVal); err != nil {
				return nil, err
			}
			if !isBuiltinOrStdlibImport(pathVal) && !seen[pathVal] {
				seen[pathVal] = true
				out = append(out, pathVal)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

// HasUnresolvedExternalImports reports whether dir (or any same-module helper
// transitively imported when ownModuleRoot is available) contains any
// non-stdlib, non-VMake-builtin import that does not belong to ownModulePath.
func HasUnresolvedExternalImports(dir, ownModulePath string) (bool, error) {
	return hasUnresolvedExternalImportsCached(dir, ownModulePath, "", nil)
}

func hasUnresolvedExternalImportsCached(dir, ownModulePath, ownModuleRoot string, cache map[string]*cachedDirScan) (bool, error) {
	entry, err := scanDirCached(dir, cache)
	if err != nil {
		return false, err
	}
	queue := slices.Clone(entry.imports)
	visited := make(map[string]bool, len(queue))
	for len(queue) > 0 {
		imp := queue[0]
		queue = queue[1:]
		if visited[imp] {
			continue
		}
		visited[imp] = true
		if ownModulePath == "" || !matchesModulePrefix(imp, ownModulePath) {
			return true, nil
		}
		if ownModuleRoot == "" {
			continue
		}
		relPkg := relativePkgInModule(imp, ownModulePath)
		pkgDir := ownModuleRoot
		if relPkg != "." {
			pkgDir = filepath.Join(ownModuleRoot, filepath.FromSlash(relPkg))
		}
		if err := verifyContained(ownModuleRoot, pkgDir, "path"); err != nil {
			continue
		}
		childEntry, err := scanDirCached(pkgDir, cache)
		if err != nil {
			continue
		}
		queue = append(queue, childEntry.imports...)
	}
	return false, nil
}

func matchesModulePrefix(importPath, modulePath string) bool {
	if modulePath == "" {
		return false
	}
	return importPath == modulePath || strings.HasPrefix(importPath, modulePath+"/")
}

func modulePathsOverlap(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

func relativePkgInModule(importPath, modulePath string) string {
	if importPath == modulePath {
		return "."
	}
	return strings.TrimPrefix(importPath, modulePath+"/")
}

func checkGoInternalVisibility(callerImport, targetImport string) error {
	segs := strings.Split(targetImport, "/")
	internalIdx := -1
	for i := len(segs) - 1; i >= 0; i-- {
		if segs[i] == "internal" {
			internalIdx = i
			break
		}
	}
	if internalIdx < 0 {
		return nil
	}
	if internalIdx == 0 {
		return nil
	}
	parentPrefix := strings.Join(segs[:internalIdx], "/")
	if callerImport == parentPrefix || strings.HasPrefix(callerImport, parentPrefix+"/") {
		return nil
	}
	return fmt.Errorf("use of internal package %q is not allowed from %q", targetImport, callerImport)
}

type scriptImportCheckResult struct {
	rootFiles          []string
	allowedPkgs        map[string]allowedScriptPkg
	importedContainers []string
	boundModules       map[string]api.BindScriptModule
	mountedModules     map[string]ScriptModuleInfo
}

func checkScriptImports(
	src Source,
	trustChecker ScriptTrustChecker,
	dirCache map[string]*cachedDirScan,
) (scriptImportCheckResult, error) {
	callerContainerID := cmp.Or(src.Container, api.LocalContainerID)

	boundModules := make(map[string]api.BindScriptModule)
	addBound := func(mod ScriptModuleInfo) {
		if mod.ModulePath == "" || mod.ModuleRoot == "" {
			return
		}
		boundModules[mod.ModulePath] = api.BindScriptModule{
			ContainerID: cmp.Or(mod.ContainerID, api.LocalContainerID),
			Dir:         filepath.Clean(mod.ModuleRoot),
		}
	}

	if src.Script.ModulePath != "" && src.Script.ModuleRoot != "" {
		addBound(ScriptModuleInfo{
			ContainerID: callerContainerID,
			ModulePath:  src.Script.ModulePath,
			ModuleRoot:  src.Script.ModuleRoot,
		})
	} else if own, ok := src.Script.ContainerModules[callerContainerID]; ok {
		addBound(own)
	}

	if src.Dir == "" {
		return scriptImportCheckResult{boundModules: boundModules}, nil
	}
	rootEntry, err := scanDirCached(src.Dir, dirCache)
	if err != nil {
		return scriptImportCheckResult{}, err
	}
	rootImports := rootEntry.imports
	if len(rootImports) == 0 {
		return scriptImportCheckResult{
			rootFiles:    rootEntry.files,
			boundModules: boundModules,
		}, nil
	}

	modules := maps.Clone(src.Script.ContainerModules)
	if modules == nil {
		modules = make(map[string]ScriptModuleInfo, 1)
	}
	info := modules[callerContainerID]
	info.ContainerID = callerContainerID
	info.ModulePath = cmp.Or(info.ModulePath, src.Script.ModulePath)
	info.ModuleRoot = cmp.Or(info.ModuleRoot, src.Script.ModuleRoot)
	modules[callerContainerID] = info

	callerImportPath := callerImportPathForSource(src, modules[callerContainerID])
	pkgLabel := cmp.Or(src.Name, callerImportPath)

	type queueItem struct {
		containerID string
		importPath  string
		imports     []string
	}
	queue := []queueItem{{
		containerID: callerContainerID,
		importPath:  callerImportPath,
		imports:     rootImports,
	}}

	allowed := make(map[string]allowedScriptPkg)
	visited := make(map[string]bool)
	mountedModules := make(map[string]ScriptModuleInfo)
	trustedContainers := make(map[string]bool)
	importedExternalSet := make(map[string]bool)
	if own := modules[callerContainerID]; own.ModulePath != "" && own.ModuleRoot != "" {
		addBound(own)
	}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]

		curMod := modules[cur.containerID]

		for _, imp := range cur.imports {
			if strings.HasPrefix(imp, "./") || strings.HasPrefix(imp, "../") || imp == "." || imp == ".." {
				return scriptImportCheckResult{}, fmt.Errorf("relative import %q is not allowed in %s", imp, cur.importPath)
			}
			for _, seg := range strings.Split(imp, "/") {
				if seg == "vendor" {
					return scriptImportCheckResult{}, fmt.Errorf("import %q containing vendor segment is not allowed in %s", imp, cur.importPath)
				}
			}

			targetMod, isCrossContainer, err := resolveImportTarget(cur.containerID, curMod, imp, modules)
			if err != nil {
				return scriptImportCheckResult{}, fmt.Errorf("%s: %w", cur.importPath, err)
			}

			// Check on-demand conflict against all modules already mounted in this interpreter closure.
			for prevCID, prevMod := range mountedModules {
				if prevCID == targetMod.ContainerID {
					continue
				}
				if modulePathsOverlap(prevMod.ModulePath, targetMod.ModulePath) {
					return scriptImportCheckResult{}, fmt.Errorf("conflicting script.module %q (%s) and %q (%s) while importing %q",
						prevMod.ModulePath, prevCID, targetMod.ModulePath, targetMod.ContainerID, imp)
				}
			}
			mountedModules[targetMod.ContainerID] = targetMod
			addBound(targetMod)

			if targetMod.ContainerID != "" && targetMod.ContainerID != api.LocalContainerID && targetMod.ContainerID != callerContainerID {
				importedExternalSet[targetMod.ContainerID] = true
			}

			relPkg := relativePkgInModule(imp, targetMod.ModulePath)
			if isCrossContainer {
				if !slices.Contains(targetMod.Exports, relPkg) {
					return scriptImportCheckResult{}, fmt.Errorf("package %q is not exported by container %q (imported by %s)", imp, targetMod.ContainerID, cur.importPath)
				}
				if targetMod.RequiresTrust && !trustedContainers[targetMod.ContainerID] {
					if targetMod.Repo == "" {
						return scriptImportCheckResult{}, fmt.Errorf("package %s imports script helper %q from container %q which has no repository identity", pkgLabel, imp, targetMod.ContainerID)
					}
					if trustChecker == nil {
						return scriptImportCheckResult{}, fmt.Errorf("package %s imports script helper %q from untrusted repository %q (no trust checker configured)", pkgLabel, imp, targetMod.Repo)
					}
					helperSrc := Source{
						Name:      targetMod.ContainerID,
						Remote:    true,
						Container: targetMod.ContainerID,
						Repo:      targetMod.Repo,
						RepoURL:   targetMod.RepoURL,
					}
					if err := trustChecker(helperSrc); err != nil {
						return scriptImportCheckResult{}, fmt.Errorf("package %s imports script helper %q from untrusted repository %q (container %s): %w", pkgLabel, imp, targetMod.Repo, targetMod.ContainerID, err)
					}
					trustedContainers[targetMod.ContainerID] = true
				}
			} else {
				if err := checkGoInternalVisibility(cur.importPath, imp); err != nil {
					return scriptImportCheckResult{}, err
				}
			}

			if visited[imp] {
				continue
			}
			visited[imp] = true

			pkgDir := targetMod.ModuleRoot
			if relPkg != "." {
				pkgDir = filepath.Join(targetMod.ModuleRoot, filepath.FromSlash(relPkg))
			}
			if err := verifyContained(targetMod.ModuleRoot, pkgDir, "path"); err != nil {
				return scriptImportCheckResult{}, fmt.Errorf("script helper %q in container %q: %w", imp, targetMod.ContainerID, err)
			}
			helperEntry, err := scanDirCached(pkgDir, dirCache)
			if err != nil {
				return scriptImportCheckResult{}, fmt.Errorf("script helper %q in container %q: %w", imp, targetMod.ContainerID, err)
			}
			pkgFiles := helperEntry.files
			if len(pkgFiles) == 0 {
				return scriptImportCheckResult{}, fmt.Errorf("script helper %q in container %q has no buildable .go files", imp, targetMod.ContainerID)
			}

			if !helperEntry.helperChecked {
				baseNames := make([]string, 0, len(pkgFiles))
				fset := token.NewFileSet()
				hasMain := false
				for _, f := range pkgFiles {
					parsed, err := parser.ParseFile(fset, f, nil, parser.PackageClauseOnly)
					if err != nil {
						return scriptImportCheckResult{}, fmt.Errorf("parse %s: %w", f, err)
					}
					if parsed.Name.Name == "main" {
						hasMain = true
					}
					baseNames = append(baseNames, filepath.Base(f))
				}
				helperEntry.baseNames = baseNames
				helperEntry.hasMainPkg = hasMain
				helperEntry.helperChecked = true
			}
			for _, f := range pkgFiles {
				if err := verifyContained(targetMod.ModuleRoot, f, "file"); err != nil {
					return scriptImportCheckResult{}, fmt.Errorf("script helper %q: %w", imp, err)
				}
			}
			if helperEntry.hasMainPkg {
				return scriptImportCheckResult{}, fmt.Errorf("cannot import package main (%q in container %q)", imp, targetMod.ContainerID)
			}

			allowed[imp] = allowedScriptPkg{
				Dir:        pkgDir,
				ModuleRoot: targetMod.ModuleRoot,
				Files:      helperEntry.baseNames,
			}
			queue = append(queue, queueItem{
				containerID: targetMod.ContainerID,
				importPath:  imp,
				imports:     helperEntry.imports,
			})
		}
	}

	var importedExternal []string
	if len(importedExternalSet) > 0 {
		importedExternal = slices.Sorted(maps.Keys(importedExternalSet))
	}

	return scriptImportCheckResult{
		rootFiles:          rootEntry.files,
		allowedPkgs:        allowed,
		importedContainers: importedExternal,
		boundModules:       boundModules,
		mountedModules:     mountedModules,
	}, nil
}

func callerImportPathForSource(src Source, ownMod ScriptModuleInfo) string {
	if ownMod.ModulePath == "" || ownMod.ModuleRoot == "" || src.Dir == "" {
		return src.Name
	}
	rel, err := filepath.Rel(ownMod.ModuleRoot, src.Dir)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return ownMod.ModulePath
	}
	return ownMod.ModulePath + "/" + filepath.ToSlash(rel)
}

func resolveImportTarget(callerCID string, callerMod ScriptModuleInfo, imp string, modules map[string]ScriptModuleInfo) (ScriptModuleInfo, bool, error) {
	type candidate struct {
		mod        ScriptModuleInfo
		isExternal bool
	}
	var matches []candidate

	if callerMod.ModulePath != "" && callerMod.ModuleRoot != "" && matchesModulePrefix(imp, callerMod.ModulePath) {
		matches = append(matches, candidate{mod: callerMod, isExternal: false})
	}
	for _, extCID := range callerMod.Imports {
		extMod, ok := modules[extCID]
		if !ok || extMod.ModulePath == "" || extMod.ModuleRoot == "" || len(extMod.Exports) == 0 {
			continue
		}
		if matchesModulePrefix(imp, extMod.ModulePath) {
			matches = append(matches, candidate{mod: extMod, isExternal: true})
		}
	}

	if len(matches) == 0 {
		// Check whether imp matches an undeclared external container for a clearer error message.
		for cid, info := range modules {
			if cid == callerCID || info.ModulePath == "" {
				continue
			}
			if matchesModulePrefix(imp, info.ModulePath) {
				if !slices.Contains(callerMod.Imports, cid) {
					return ScriptModuleInfo{}, false, fmt.Errorf("import %q targets container %q which is not listed in container %q script.imports", imp, cid, callerCID)
				}
				if len(info.Exports) == 0 {
					return ScriptModuleInfo{}, false, fmt.Errorf("import %q targets container %q which has no script.exports", imp, cid)
				}
			}
		}
		return ScriptModuleInfo{}, false, fmt.Errorf("cannot resolve import %q in container %q", imp, callerCID)
	}

	if len(matches) > 1 {
		slices.SortFunc(matches, func(a, b candidate) int {
			return cmp.Compare(a.mod.ContainerID, b.mod.ContainerID)
		})
		parts := make([]string, 0, len(matches))
		for _, m := range matches {
			parts = append(parts, fmt.Sprintf("%s (%q)", m.mod.ContainerID, m.mod.ModulePath))
		}
		return ScriptModuleInfo{}, false, fmt.Errorf("ambiguous/conflicting script.module for import %q: matches %s", imp, strings.Join(parts, " and "))
	}

	return matches[0].mod, matches[0].isExternal, nil
}

func verifyContained(root, target, kind string) error {
	_, escaped, err := internalfs.ResolveContained(root, target)
	if err != nil {
		return err
	}
	if escaped {
		return fmt.Errorf("%s %s escapes module root %s", kind, target, root)
	}
	return nil
}
