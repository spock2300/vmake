package buildscript

import (
	"fmt"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/traefik/yaegi/stdlib"
	"github.com/traefik/yaegi/stdlib/unrestricted"

	"github.com/spock2300/vmake/internal/gosrc"
	"github.com/spock2300/vmake/pkg/api"
)

func isBuiltinOrStdlibImport(importPath string) bool {
	if importPath == "github.com/spock2300/vmake/pkg/api" ||
		importPath == "github.com/spock2300/vmake/pkg/toolchain" {
		return true
	}
	for key := range stdlib.Symbols {
		if stripYaegiSymbolPkgName(key) == importPath {
			return true
		}
	}
	for key := range unrestricted.Symbols {
		if stripYaegiSymbolPkgName(key) == importPath {
			return true
		}
	}
	return false
}

func stripYaegiSymbolPkgName(symKey string) string {
	idx := strings.LastIndex(symKey, "/")
	if idx <= 0 {
		return symKey
	}
	return symKey[:idx]
}

// ScanDirImports returns sorted unique non-stdlib, non-VMake-builtin import
// paths referenced by the host-platform Go files in dir.
func ScanDirImports(dir string) ([]string, error) {
	files, err := gosrc.ListGoFiles(dir)
	if err != nil {
		return nil, err
	}
	return scanFilesImports(files)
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
			if isBuiltinOrStdlibImport(pathVal) {
				continue
			}
			if !seen[pathVal] {
				seen[pathVal] = true
				out = append(out, pathVal)
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// HasUnresolvedExternalImports reports whether dir contains any non-stdlib,
// non-VMake-builtin import that does not belong to ownModulePath.
func HasUnresolvedExternalImports(dir, ownModulePath string) (bool, error) {
	imports, err := ScanDirImports(dir)
	if err != nil {
		return false, err
	}
	for _, imp := range imports {
		if ownModulePath != "" && matchesModulePrefix(imp, ownModulePath) {
			continue
		}
		return true, nil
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

func checkScriptImports(src Source, trustChecker ScriptTrustChecker) (map[string]allowedScriptPkg, []string, map[string]api.BindScriptModule, error) {
	callerContainerID := src.Container
	if callerContainerID == "" {
		callerContainerID = api.LocalContainerID
	}

	boundModules := make(map[string]api.BindScriptModule)
	addBound := func(mod ScriptModuleInfo) {
		if mod.ModulePath == "" || mod.ModuleRoot == "" {
			return
		}
		cid := mod.ContainerID
		if cid == "" {
			cid = api.LocalContainerID
		}
		boundModules[mod.ModulePath] = api.BindScriptModule{
			ContainerID: cid,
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
		return nil, nil, boundModules, nil
	}
	rootFiles, err := gosrc.ListGoFiles(src.Dir)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("list go files in %s: %w", src.Dir, err)
	}
	rootImports, err := scanFilesImports(rootFiles)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(rootImports) == 0 {
		return nil, nil, boundModules, nil
	}

	modules := make(map[string]ScriptModuleInfo, len(src.Script.ContainerModules)+1)
	for cid, info := range src.Script.ContainerModules {
		modules[cid] = info
	}
	if _, ok := modules[callerContainerID]; !ok {
		modules[callerContainerID] = ScriptModuleInfo{
			ContainerID: callerContainerID,
			ModulePath:  src.Script.ModulePath,
			ModuleRoot:  src.Script.ModuleRoot,
		}
	} else {
		info := modules[callerContainerID]
		if info.ModulePath == "" {
			info.ModulePath = src.Script.ModulePath
		}
		if info.ModuleRoot == "" {
			info.ModuleRoot = src.Script.ModuleRoot
		}
		modules[callerContainerID] = info
	}

	callerImportPath := callerImportPathForSource(src, modules[callerContainerID])
	pkgLabel := src.Name
	if pkgLabel == "" {
		pkgLabel = callerImportPath
	}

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
				return nil, nil, nil, fmt.Errorf("relative import %q is not allowed in %s", imp, cur.importPath)
			}
			for _, seg := range strings.Split(imp, "/") {
				if seg == "vendor" {
					return nil, nil, nil, fmt.Errorf("import %q containing vendor segment is not allowed in %s", imp, cur.importPath)
				}
			}

			targetMod, isCrossContainer, err := resolveImportTarget(cur.containerID, curMod, imp, modules)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("%s: %w", cur.importPath, err)
			}

			// Check on-demand conflict against all modules already mounted in this interpreter closure.
			for prevCID, prevMod := range mountedModules {
				if prevCID == targetMod.ContainerID {
					continue
				}
				if modulePathsOverlap(prevMod.ModulePath, targetMod.ModulePath) {
					return nil, nil, nil, fmt.Errorf("conflicting script.module %q (%s) and %q (%s) while importing %q",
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
					return nil, nil, nil, fmt.Errorf("package %q is not exported by container %q (imported by %s)", imp, targetMod.ContainerID, cur.importPath)
				}
				if targetMod.RequiresTrust && !trustedContainers[targetMod.ContainerID] {
					if targetMod.Repo == "" {
						return nil, nil, nil, fmt.Errorf("package %s imports script helper %q from container %q which has no repository identity", pkgLabel, imp, targetMod.ContainerID)
					}
					if trustChecker == nil {
						return nil, nil, nil, fmt.Errorf("package %s imports script helper %q from untrusted repository %q (no trust checker configured)", pkgLabel, imp, targetMod.Repo)
					}
					helperSrc := Source{
						Name:      targetMod.ContainerID,
						Origin:    api.SourceRemote,
						Container: targetMod.ContainerID,
						Repo:      targetMod.Repo,
						RepoURL:   targetMod.RepoURL,
					}
					if err := trustChecker(helperSrc); err != nil {
						return nil, nil, nil, fmt.Errorf("package %s imports script helper %q from untrusted repository %q (container %s): %w", pkgLabel, imp, targetMod.Repo, targetMod.ContainerID, err)
					}
					trustedContainers[targetMod.ContainerID] = true
				}
			} else {
				if err := checkGoInternalVisibility(cur.importPath, imp); err != nil {
					return nil, nil, nil, err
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
			if err := verifyContainedDir(targetMod.ModuleRoot, pkgDir); err != nil {
				return nil, nil, nil, fmt.Errorf("script helper %q in container %q: %w", imp, targetMod.ContainerID, err)
			}
			pkgFiles, err := gosrc.ListGoFiles(pkgDir)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("script helper %q in container %q: %w", imp, targetMod.ContainerID, err)
			}
			if len(pkgFiles) == 0 {
				return nil, nil, nil, fmt.Errorf("script helper %q in container %q has no buildable .go files", imp, targetMod.ContainerID)
			}

			// Validate package name (reject package main) and collect imports.
			baseNames := make([]string, 0, len(pkgFiles))
			fset := token.NewFileSet()
			for _, f := range pkgFiles {
				if err := verifyContainedFile(targetMod.ModuleRoot, f); err != nil {
					return nil, nil, nil, fmt.Errorf("script helper %q: %w", imp, err)
				}
				parsed, err := parser.ParseFile(fset, f, nil, parser.PackageClauseOnly)
				if err != nil {
					return nil, nil, nil, fmt.Errorf("parse %s: %w", f, err)
				}
				if parsed.Name.Name == "main" {
					return nil, nil, nil, fmt.Errorf("cannot import package main (%q in container %q)", imp, targetMod.ContainerID)
				}
				baseNames = append(baseNames, filepath.Base(f))
			}

			childImports, err := scanFilesImports(pkgFiles)
			if err != nil {
				return nil, nil, nil, err
			}
			allowed[imp] = allowedScriptPkg{
				Dir:        pkgDir,
				ModuleRoot: targetMod.ModuleRoot,
				Files:      baseNames,
			}
			queue = append(queue, queueItem{
				containerID: targetMod.ContainerID,
				importPath:  imp,
				imports:     childImports,
			})
		}
	}

	var importedExternal []string
	if len(importedExternalSet) > 0 {
		importedExternal = make([]string, 0, len(importedExternalSet))
		for cid := range importedExternalSet {
			importedExternal = append(importedExternal, cid)
		}
		sort.Strings(importedExternal)
	}

	return allowed, importedExternal, boundModules, nil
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
		sort.Slice(matches, func(i, j int) bool {
			return matches[i].mod.ContainerID < matches[j].mod.ContainerID
		})
		parts := make([]string, 0, len(matches))
		for _, m := range matches {
			parts = append(parts, fmt.Sprintf("%s (%q)", m.mod.ContainerID, m.mod.ModulePath))
		}
		return ScriptModuleInfo{}, false, fmt.Errorf("ambiguous/conflicting script.module for import %q: matches %s", imp, strings.Join(parts, " and "))
	}

	return matches[0].mod, matches[0].isExternal, nil
}

func verifyContainedDir(root, dir string) error {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	if !withinDir(realRoot, realDir) {
		return fmt.Errorf("path %s escapes module root %s", dir, root)
	}
	return nil
}

func verifyContainedFile(root, file string) error {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	realFile, err := filepath.EvalSymlinks(file)
	if err != nil {
		return err
	}
	if !withinDir(realRoot, realFile) {
		return fmt.Errorf("file %s escapes module root %s", file, root)
	}
	return nil
}
