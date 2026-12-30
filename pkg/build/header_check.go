package build

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/pkg/api"
)

// pathCanonCache memoizes symlink resolution per directory and per path so
// header auditing never runs redundant filepath.EvalSymlinks syscalls across
// files in the same directory or repeated checks within one build.
type pathCanonCache struct {
	mu   sync.Mutex
	dirs map[string]string
	real map[string]string
}

func newPathCanonCache() *pathCanonCache {
	return &pathCanonCache{
		dirs: make(map[string]string),
		real: make(map[string]string),
	}
}

func (c *pathCanonCache) cached(table map[string]string, key string, compute func() string) string {
	c.mu.Lock()
	if hit, ok := table[key]; ok {
		c.mu.Unlock()
		return hit
	}
	c.mu.Unlock()

	real := compute()
	c.mu.Lock()
	table[key] = real
	c.mu.Unlock()
	return real
}

// realPath resolves symlinks for abs using directory-level caching.
// When abs itself is a symlink (or has not yet been created), it resolves via
// filepath.EvalSymlinks or the nearest existing ancestor; for regular files
// inside a directory, the parent directory's real path is resolved once and
// joined with filepath.Base(abs).
func (c *pathCanonCache) realPath(abs string) string {
	if abs == "" {
		return ""
	}
	if c == nil {
		return evalCleanNearestAncestor(abs)
	}
	return c.cached(c.real, abs, func() string { return c.resolveWithDirCache(abs) })
}

func (c *pathCanonCache) resolveWithDirCache(abs string) string {
	parent := filepath.Dir(abs)
	if parent == abs {
		return abs
	}
	// Resolve parent directory once and reuse across all sibling files.
	realParent := c.realDir(parent)
	base := filepath.Base(abs)
	if realParent != "" {
		cand := filepath.Join(realParent, base)
		if info, err := os.Lstat(cand); err == nil {
			if info.Mode()&os.ModeSymlink == 0 {
				return filepath.Clean(cand)
			}
			// Base entry itself is a symlink: resolve it directly.
			return evalCleanNearestAncestor(cand)
		}
		return filepath.Clean(cand)
	}
	return evalCleanNearestAncestor(abs)
}

func (c *pathCanonCache) realDir(dir string) string {
	return c.cached(c.dirs, dir, func() string { return evalCleanNearestAncestor(dir) })
}

type allowedInclude struct {
	path     string
	realPath string
	rules    []string
	isFile   bool
}

func newAllowedInclude(rawPath string, rules []string, canon *pathCanonCache) (allowedInclude, bool) {
	if strings.TrimSpace(rawPath) == "" {
		return allowedInclude{}, false
	}
	abs := cleanAbs(rawPath)
	if abs == "" {
		return allowedInclude{}, false
	}
	real := canon.realPath(abs)
	isFile := false
	if info, err := os.Stat(abs); err == nil && !info.IsDir() {
		isFile = true
	}
	return allowedInclude{
		path:     abs,
		realPath: real,
		rules:    rules,
		isFile:   isFile,
	}, true
}

func (a allowedInclude) matches(absHeader string) bool {
	if absHeader == "" || a.path == "" {
		return false
	}
	var matched bool
	if a.isFile {
		matched = absHeader == a.path || (a.realPath != "" && absHeader == a.realPath)
	} else {
		matched = hasPathPrefix(absHeader, a.path) || (a.realPath != "" && hasPathPrefix(absHeader, a.realPath))
	}
	if !matched {
		return false
	}
	if len(a.rules) > 0 {
		return MatchPatterns(a.rules, filepath.Base(absHeader))
	}
	return true
}

func (a allowedInclude) matchesEither(abs, real string) bool {
	return a.matches(abs) || (real != "" && real != abs && a.matches(real))
}

type pkgDirEntry struct {
	dir     string
	pkgName string
}

type headerOwnerIndex struct {
	entries []pkgDirEntry
}

func (a *headerAuditor) getHeaderOwners() *headerOwnerIndex {
	a.headerOwnersOnce.Do(func() {
		a.headerOwners = a.buildHeaderOwnerIndex()
	})
	return a.headerOwners
}

func (a *headerAuditor) buildHeaderOwnerIndex() *headerOwnerIndex {
	seen := make(map[pkgDirEntry]bool)
	hasPkgAtDir := make(map[string]bool)

	addEntry := func(pkgName, raw string, onlyIfUnowned bool) {
		if strings.TrimSpace(raw) == "" {
			return
		}
		abs := cleanAbs(raw)
		if abs == "" {
			return
		}
		for _, p := range a.pathVariants(abs) {
			if onlyIfUnowned && hasPkgAtDir[p] {
				continue
			}
			seen[pkgDirEntry{dir: p, pkgName: pkgName}] = true
			if !onlyIfUnowned {
				hasPkgAtDir[p] = true
			}
		}
	}

	for _, name := range slices.Sorted(maps.Keys(a.env.Packages)) {
		if name == "" {
			continue
		}
		spec := a.env.Packages[name]
		if spec.WorkspaceDir != "" {
			addEntry(name, spec.WorkspaceDir, false)
		}
		if info := spec.Info; info != nil {
			addEntry(name, info.RecipeDir, false)
			if info.BuildDir != "" || info.BuildKey != "" {
				addEntry(name, resolveWorkPath(info.RecipeDir, info.EffectiveBuildDir()), false)
			}
			if info.StagingDir != "" {
				addEntry(name, resolveWorkPath(info.RecipeDir, info.StagingDir), false)
			}
		}
		if spec.Pkg != nil {
			addEntry(name, spec.Pkg.RecipeDir(), false)
		}
		if spec.SourceDir != "" {
			addEntry(name, spec.SourceDir, false)
		}
		if bctx := spec.BuildCtx; bctx != nil {
			bdirs := api.BindBuildContextDirs(bctx)
			addEntry(name, bctx.RecipeDir(), false)
			addEntry(name, bctx.SourceDir(), false)
			addEntry(name, bdirs.BuildDir, false)
			addEntry(name, bdirs.StagingDir, false)
		}
	}

	if a.env.RootDir != "" {
		for _, sub := range []string{".vmake_deps", ".vmake", "install", "build"} {
			addEntry("", filepath.Join(a.env.RootDir, sub), true)
		}
	}
	for _, spec := range a.env.Packages {
		if spec.WorkspaceDir == "" {
			continue
		}
		for _, sub := range []string{".vmake_deps", ".vmake", "install"} {
			addEntry("", filepath.Join(spec.WorkspaceDir, sub), true)
		}
	}

	entries := slices.Collect(maps.Keys(seen))
	slices.SortFunc(entries, func(a, b pkgDirEntry) int {
		return cmp.Or(cmp.Compare(len(b.dir), len(a.dir)), cmp.Compare(a.dir, b.dir), cmp.Compare(a.pkgName, b.pkgName))
	})
	return &headerOwnerIndex{entries: entries}
}

func (a *headerAuditor) pathVariants(abs string) []string {
	if abs == "" {
		return nil
	}
	real := a.env.canonCache.realPath(abs)
	if real != "" && real != abs {
		return []string{abs, real}
	}
	return []string{abs}
}

func (idx *headerOwnerIndex) ownerOfFor(absPath, currentPkg string) string {
	if idx == nil || absPath == "" {
		return ""
	}
	matchedDir := ""
	firstOwner := ""
	for _, e := range idx.entries {
		if matchedDir != "" && e.dir != matchedDir {
			break
		}
		if hasPathPrefix(absPath, e.dir) {
			matchedDir = e.dir
			if e.pkgName == currentPkg {
				return currentPkg
			}
			if firstOwner == "" {
				firstOwner = e.pkgName
			}
		}
	}
	return firstOwner
}

func (a *headerAuditor) isFirstPartyPkg(pkgName string) bool {
	if a.env.Graph != nil && a.env.Graph.PkgMeta != nil {
		if meta, ok := a.env.Graph.PkgMeta[pkgName]; ok {
			return meta.IsFirstParty()
		}
	}
	return true
}

func (a *headerAuditor) hasDirectSourceDep(fromPkg, toPkg string) bool {
	if a.env.Graph == nil || a.env.Graph.PkgMeta == nil || fromPkg == "" || toPkg == "" {
		return false
	}
	return slices.Contains(a.env.Graph.PkgMeta[fromPkg].SourceDeps, toPkg)
}

func (a *headerAuditor) isPkgBuildProduct(pkgName, absPath string) bool {
	spec, ok := a.env.Packages[pkgName]
	if !ok || absPath == "" {
		return false
	}
	for _, p := range a.pathVariants(absPath) {
		if spec.Info != nil && buildProductPath(spec.Info, spec.Info.RecipeDir, p) {
			return true
		}
		if bctx := spec.BuildCtx; bctx != nil {
			bdirs := api.BindBuildContextDirs(bctx)
			for _, dir := range []string{bdirs.BuildDir, bdirs.StagingDir} {
				if cleanDir := cleanAbs(dir); cleanDir != "" && hasPathPrefix(p, cleanDir) {
					return true
				}
			}
		}
	}
	return false
}

func (a *headerAuditor) populateHeaderBoundaries(node *BuildNode, resolved *ResolvedTarget) {
	resolved.DeclaredDepPkgs = make(map[string]bool)
	resolved.DirectDepPkgs = make(map[string]bool)
	if a.env.Graph == nil || node == nil {
		return
	}

	surf, err := a.env.Graph.compileSurface(node.FullName)
	if err != nil {
		return
	}

	appendTo := func(dst *[]allowedInclude) func(string, []string) {
		return func(raw string, rules []string) {
			if inc, ok := newAllowedInclude(raw, rules, a.env.canonCache); ok {
				*dst = append(*dst, inc)
			}
		}
	}
	appendAllowed := appendTo(&resolved.AllowedPublicIncludes)
	appendDirectAllowed := appendTo(&resolved.DirectAllowedPublicIncludes)

	resolveDepNodeInclude := func(depPkgName, pubInc string) string {
		if depPkg := a.env.Packages[depPkgName].Info; depPkg != nil {
			if strings.HasPrefix(pubInc, api.BindBuildDirToken()) && depPkg.BuildDir == "" && depPkg.BuildKey == "" {
				return ""
			}
			return depPkg.ResolvePath(pubInc)
		}
		return ""
	}

	for _, depPkgName := range surf.DeclaredPkgs {
		resolved.DeclaredDepPkgs[depPkgName] = true
		if depPkg := a.env.Packages[depPkgName].Info; depPkg != nil && depPkg.StagingDir != "" {
			appendAllowed(filepath.Join(depPkg.StagingDir, "include"), nil)
		}
	}
	for _, depPkgName := range surf.DirectPkgs {
		resolved.DirectDepPkgs[depPkgName] = true
		if a.env.Graph.PkgMeta != nil && a.env.Graph.PkgMeta[depPkgName].Unmaterialized {
			if depPkg := a.env.Packages[depPkgName].Info; depPkg != nil && depPkg.StagingDir != "" {
				appendDirectAllowed(filepath.Join(depPkg.StagingDir, "include"), nil)
			}
		}
	}

	owners := a.getHeaderOwners()
	if a.env.Graph.PkgMeta != nil {
		for _, srcDepPkg := range a.env.Graph.PkgMeta[node.PkgName].SourceDeps {
			resolved.DeclaredDepPkgs[srcDepPkg] = true
			resolved.DirectDepPkgs[srcDepPkg] = true
		}
		if pkgInfo := a.env.Packages[node.PkgName].Info; pkgInfo != nil && node.Target != nil {
			sourceDir := pkgInfo.RecipeDir
			buildDir := pkgInfo.EffectiveBuildDir()
			addOwnCrossInclude := func(raw string, rules []string) {
				if strings.TrimSpace(raw) == "" || strings.HasPrefix(raw, api.BindBuildDirToken()) || isParentRelative(raw) {
					return
				}
				abs := cleanAbs(resolvePkgPath(sourceDir, buildDir, raw))
				if owner := a.crossPkgOwner(owners, node.PkgName, abs); owner != "" && a.hasDirectSourceDep(node.PkgName, owner) {
					appendAllowed(abs, rules)
					appendDirectAllowed(abs, rules)
				}
			}
			for _, inc := range node.Target.Includes() {
				addOwnCrossInclude(inc, nil)
			}
			for _, pubInc := range node.Target.PublicIncludes() {
				addOwnCrossInclude(pubInc, api.BindTargetIncludeRule(node.Target, pubInc))
			}
		}
	}

	collectNodeIncludes := func(depNode *BuildNode, emit func(string, []string)) {
		if depNode == nil || depNode.Target == nil {
			return
		}
		depSpec := a.env.Packages[depNode.PkgName]
		for _, pubInc := range depNode.Target.PublicIncludes() {
			if strings.TrimSpace(pubInc) == "" {
				continue
			}
			rules := api.BindTargetIncludeRule(depNode.Target, pubInc)
			resolvedInc := resolveDepNodeInclude(depNode.PkgName, pubInc)
			if depNode.PkgName != node.PkgName && resolvedInc != "" {
				if owner := a.crossPkgOwner(owners, depNode.PkgName, cleanAbs(resolvedInc)); owner != "" &&
					!a.hasDirectSourceDep(depNode.PkgName, owner) && !a.hasDirectSourceDep(node.PkgName, owner) {
					continue
				}
			}
			if resolvedInc != "" {
				emit(resolvedInc, rules)
			}
			if srcDir := depSpec.SourceDir; srcDir != "" {
				if !filepath.IsAbs(pubInc) && !strings.HasPrefix(pubInc, api.BindBuildDirToken()) {
					srcAlt := filepath.Join(srcDir, pubInc)
					if cleanAbs(srcAlt) != cleanAbs(resolvedInc) {
						emit(srcAlt, rules)
					}
				}
			}
		}
		if depPkg := depSpec.Info; depPkg != nil && depPkg.StagingDir != "" {
			emit(filepath.Join(depPkg.StagingDir, "include"), nil)
		}
	}

	for _, depNode := range surf.Transitive {
		collectNodeIncludes(depNode, appendAllowed)
	}
	for _, depNode := range surf.Direct {
		collectNodeIncludes(depNode, appendDirectAllowed)
	}
}

func (r *ResolvedTarget) allowsHeader(absHeader, realHeader string) bool {
	return matchesAnyInclude(r.AllowedPublicIncludes, absHeader, realHeader)
}

func (r *ResolvedTarget) allowsDirectHeader(absHeader, realHeader string) bool {
	return matchesAnyInclude(r.DirectAllowedPublicIncludes, absHeader, realHeader)
}

func matchesAnyInclude(list []allowedInclude, absHeader, realHeader string) bool {
	if absHeader == "" {
		return false
	}
	for _, inc := range list {
		if inc.matchesEither(absHeader, realHeader) {
			return true
		}
	}
	return false
}

func (r *ResolvedTarget) allowsIncludeDir(absDir, realDir string) bool {
	if absDir == "" {
		return false
	}
	for _, inc := range r.AllowedPublicIncludes {
		if !inc.isFile && len(inc.rules) == 0 && inc.matchesEither(absDir, realDir) {
			return true
		}
	}
	return false
}

func (a *headerAuditor) crossPkgOwner(owners *headerOwnerIndex, currentPkg, absPath string) string {
	for _, p := range a.pathVariants(absPath) {
		owner := owners.ownerOfFor(p, currentPkg)
		if owner != "" && owner != currentPkg && !a.isTargetlessAncestor(owner, currentPkg) {
			return owner
		}
	}
	return ""
}

func stripGlobBase(pattern string) string {
	idx := strings.IndexAny(pattern, "*?[")
	if idx < 0 {
		return pattern
	}
	prefix := pattern[:idx]
	if slash := strings.LastIndexAny(prefix, `/\`); slash >= 0 {
		if slash == 0 {
			return prefix[:1]
		}
		return prefix[:slash]
	}
	return "."
}

func isParentRelative(raw string) bool {
	if filepath.IsAbs(raw) {
		return false
	}
	slash := filepath.ToSlash(filepath.Clean(raw))
	return slash == ".." || strings.HasPrefix(slash, "../")
}

func headerInclusionError(resolved *ResolvedTarget, src, displayH, owner string) error {
	if !resolved.DeclaredDepPkgs[owner] {
		return fmt.Errorf(
			"undeclared header dependency: target %s (%s) includes %q owned by package %q, which is not a declared dependency (add AddDeps(%q))",
			resolved.Node.FullName, src, displayH, owner, owner,
		)
	}
	return fmt.Errorf(
		"private header inclusion: target %s (%s) includes private header %q of package %q (not exposed via AddPublicIncludes)",
		resolved.Node.FullName, src, displayH, owner,
	)
}

func transitiveInclusionError(resolved *ResolvedTarget, src, spec, owner string) error {
	return fmt.Errorf(
		"transitive header inclusion: target %s (%s) directly includes %q of package %q, which is only transitively reachable (add direct AddDeps(%q))",
		resolved.Node.FullName, src, spec, owner, owner,
	)
}

func (a *headerAuditor) checkTargetDeclaredPaths(resolved *ResolvedTarget, sourceDir, buildDir string) error {
	if resolved == nil || resolved.Node == nil || resolved.Node.Target == nil || sourceDir == "" {
		return nil
	}
	node := resolved.Node
	if !a.isFirstPartyPkg(node.PkgName) {
		return nil
	}
	owners := a.getHeaderOwners()
	t := node.Target
	crossOwner := func(raw string) (string, string) {
		if strings.TrimSpace(raw) == "" || strings.HasPrefix(raw, api.BindBuildDirToken()) {
			return "", ""
		}
		abs := cleanAbs(resolvePkgPath(sourceDir, buildDir, raw))
		return abs, a.crossPkgOwner(owners, node.PkgName, abs)
	}

	for _, raw := range t.Files() {
		if strings.TrimSpace(raw) == "" || strings.HasPrefix(raw, api.BindBuildDirToken()) {
			continue
		}
		if ownerPkg, crossUnit, ok := parseTargetOutputOwner(raw); ok {
			if crossUnit || ownerPkg != node.PkgName {
				return fmt.Errorf(
					"cross-package source path: target %s AddFiles(%q) references package %q (use TargetObject + AddObjectInputs or same-package code generation)",
					node.FullName, raw, ownerPkg,
				)
			}
			continue
		}
		if _, owner := crossOwner(stripGlobBase(raw)); owner != "" {
			if !a.hasDirectSourceDep(node.PkgName, owner) || isParentRelative(raw) {
				return fmt.Errorf(
					"cross-package source path: target %s AddFiles(%q) points into package %q",
					node.FullName, raw, owner,
				)
			}
		}
	}

	if prebuilt := t.Prebuilt(); prebuilt != "" {
		if _, owner := crossOwner(prebuilt); owner != "" {
			return fmt.Errorf(
				"cross-package prebuilt path: target %s SetPrebuilt(%q) points into package %q",
				node.FullName, prebuilt, owner,
			)
		}
	}

	for _, raw := range t.PublicIncludes() {
		if _, owner := crossOwner(raw); owner != "" {
			if !a.hasDirectSourceDep(node.PkgName, owner) || isParentRelative(raw) {
				return fmt.Errorf(
					"cross-package public include: target %s AddPublicIncludes(%q) points into package %q",
					node.FullName, raw, owner,
				)
			}
		}
	}

	for _, raw := range t.Includes() {
		abs, owner := crossOwner(raw)
		if owner == "" {
			continue
		}
		if !resolved.DeclaredDepPkgs[owner] {
			return fmt.Errorf(
				"undeclared header dependency: target %s includes directory %q owned by package %q, which is not a declared dependency (add AddDeps(%q))",
				node.FullName, raw, owner, owner,
			)
		}
		real := a.env.canonCache.realPath(abs)
		if !resolved.allowsIncludeDir(abs, real) {
			return fmt.Errorf(
				"private header inclusion: target %s includes private directory %q of package %q (not exposed via AddPublicIncludes)",
				node.FullName, raw, owner,
			)
		}
		if isParentRelative(raw) {
			return fmt.Errorf(
				"cross-package relative include: target %s AddIncludes(%q) escapes into package %q (rely on AddDeps + AddPublicIncludes instead of ../)",
				node.FullName, raw, owner,
			)
		}
	}

	consumed := make(map[string]bool)
	for _, raw := range api.BindTargetConsumedOutputs(t) {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		consumed[raw] = true
		for _, p := range a.pathVariants(cleanAbs(resolvePkgPath(sourceDir, buildDir, raw))) {
			consumed[p] = true
		}
	}

	for _, raw := range t.Inputs() {
		if strings.TrimSpace(raw) == "" || strings.HasPrefix(raw, api.BindBuildDirToken()) ||
			strings.HasPrefix(raw, api.BindTargetOutputTokenPrefix()) || consumed[raw] {
			continue
		}
		if hasGlobMeta(raw) {
			if filepath.IsAbs(raw) || strings.HasPrefix(filepath.ToSlash(raw), "/") {
				allowedRoots := allowedPackageInputGlobRoots(a.env.Graph, a.env.Packages, node.PkgName, resolved.DeclaredDepPkgs)
				if matchAllowedGlobRoot(raw, allowedRoots) == "" {
					return fmt.Errorf(
						"target %s: AddInputs(%q): wildcards are only allowed for paths inside RecipeDir(), SourceDir(), or DepSourceDir()",
						node.FullName, raw,
					)
				}
				continue
			}
			if isParentRelative(raw) {
				return fmt.Errorf(
					"target %s: AddInputs(%q): wildcard pattern cannot escape RecipeDir()",
					node.FullName, raw,
				)
			}
			continue
		}
		if isParentRelative(raw) {
			if _, owner := crossOwner(raw); owner != "" {
				return fmt.Errorf(
					"cross-package relative input: target %s AddInputs(%q) escapes into package %q (use UseTargetOutput or DepSourceDir instead of ../)",
					node.FullName, raw, owner,
				)
			}
			continue
		}
		abs, owner := crossOwner(raw)
		if owner == "" || consumed[abs] {
			continue
		}
		if a.isPkgBuildProduct(owner, abs) {
			return fmt.Errorf(
				"cross-package build output input: target %s AddInputs(%q) points into build directory of package %q (use AddNamedOutput and UseTargetOutput)",
				node.FullName, raw, owner,
			)
		}
	}

	return nil
}

type directInclude struct {
	spec    string
	quoted  bool
	guarded bool
}

var standardCHeaders = map[string]bool{
	"assert.h": true, "complex.h": true, "ctype.h": true, "dirent.h": true,
	"dlfcn.h": true, "endian.h": true, "errno.h": true, "fcntl.h": true,
	"fenv.h": true, "float.h": true, "fnmatch.h": true, "getopt.h": true,
	"glob.h": true, "grp.h": true, "iconv.h": true, "inttypes.h": true,
	"iso646.h": true, "langinfo.h": true, "libgen.h": true, "limits.h": true,
	"locale.h": true, "malloc.h": true, "math.h": true, "memory.h": true,
	"mqueue.h": true, "netdb.h": true, "poll.h": true, "pthread.h": true,
	"pwd.h": true, "regex.h": true, "sched.h": true, "search.h": true,
	"semaphore.h": true, "setjmp.h": true, "signal.h": true, "spawn.h": true,
	"stdalign.h": true, "stdarg.h": true, "stdatomic.h": true, "stdbool.h": true,
	"stddef.h": true, "stdint.h": true, "stdio.h": true, "stdlib.h": true,
	"stdnoreturn.h": true, "string.h": true, "strings.h": true, "syslog.h": true,
	"tar.h": true, "termios.h": true, "tgmath.h": true, "threads.h": true,
	"time.h": true, "uchar.h": true, "unistd.h": true, "utime.h": true,
	"wchar.h": true, "wctype.h": true,
}

func isStandardCHeader(spec string) bool {
	s := filepath.ToSlash(strings.TrimSpace(spec))
	if standardCHeaders[s] {
		return true
	}
	for _, prefix := range []string{"sys/", "arpa/", "netinet/", "net/", "machine/", "bits/", "asm/"} {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

func parseDirectIncludes(absSrc string) []directInclude {
	data, err := os.ReadFile(absSrc)
	if err != nil || len(data) == 0 {
		return nil
	}
	var out []directInclude
	inBlockComment := false
	ifDepth := 0

	var stripped strings.Builder
	lines := strings.Split(string(data), "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSuffix(lines[i], "\r")
		for strings.HasSuffix(line, `\`) && i+1 < len(lines) {
			i++
			line = line[:len(line)-1] + strings.TrimSuffix(lines[i], "\r")
		}
		stripped.Reset()
		inStr := byte(0)
		for j := 0; j < len(line); j++ {
			ch := line[j]
			if inBlockComment {
				if ch == '*' && j+1 < len(line) && line[j+1] == '/' {
					inBlockComment = false
					j++
					stripped.WriteByte(' ')
				}
				continue
			}
			if inStr != 0 {
				stripped.WriteByte(ch)
				if ch == '\\' && j+1 < len(line) {
					j++
					stripped.WriteByte(line[j])
				} else if ch == inStr {
					inStr = 0
				}
				continue
			}
			if ch == '/' && j+1 < len(line) {
				if line[j+1] == '/' {
					break
				}
				if line[j+1] == '*' {
					inBlockComment = true
					j++
					stripped.WriteByte(' ')
					continue
				}
			}
			if ch == '"' || ch == '\'' {
				inStr = ch
			}
			stripped.WriteByte(ch)
		}
		s := strings.TrimSpace(stripped.String())
		if !strings.HasPrefix(s, "#") {
			continue
		}
		rest := strings.TrimSpace(s[1:])
		if rest == "" {
			continue
		}
		endKw := 0
		for endKw < len(rest) && ((rest[endKw] >= 'a' && rest[endKw] <= 'z') || (rest[endKw] >= 'A' && rest[endKw] <= 'Z') || rest[endKw] == '_') {
			endKw++
		}
		kw := rest[:endKw]
		arg := strings.TrimSpace(rest[endKw:])
		switch kw {
		case "if", "ifdef", "ifndef":
			ifDepth++
		case "endif":
			if ifDepth > 0 {
				ifDepth--
			}
		case "include":
			if len(arg) < 3 || (arg[0] != '"' && arg[0] != '<') {
				continue
			}
			closeCh := byte('>')
			if arg[0] == '"' {
				closeCh = '"'
			}
			if end := strings.IndexByte(arg[1:], closeCh); end > 0 {
				out = append(out, directInclude{
					spec:    arg[1 : 1+end],
					quoted:  arg[0] == '"',
					guarded: ifDepth > 0,
				})
			}
		}
	}
	return out
}

func (a *headerAuditor) isUpstreamGitSource(pkgName, absSrc string) bool {
	isGitTreeOf := func(p string) bool {
		if a.env.Graph != nil && a.env.Graph.PkgMeta != nil && a.env.Graph.PkgMeta[p].Linked {
			return false
		}
		spec := a.env.Packages[p]
		upstream := cleanAbs(spec.SourceDir)
		if upstream == "" {
			return false
		}
		srcDir := cleanAbs(spec.recipeDir())
		if upstream == srcDir {
			return false
		}
		return hasPathPrefix(absSrc, upstream)
	}
	if isGitTreeOf(pkgName) {
		return true
	}
	if a.env.Graph != nil && a.env.Graph.PkgMeta != nil {
		for _, srcDepPkg := range a.env.Graph.PkgMeta[pkgName].SourceDeps {
			if isGitTreeOf(srcDepPkg) {
				return true
			}
		}
	}
	return false
}

// headerObservation is a single normalized header inclusion candidate produced
// by either depfile discovery or static #include scanning.
type headerObservation struct {
	absPath      string
	realPath     string
	owner        string
	display      string // fallback display path for headerInclusionError
	directSpec   string // non-empty when directly included by the source file
	checkTrans   bool   // enforce direct-dep rule in addition to public visibility
	skipVisCheck bool   // already validated as publicly allowed
}

func (a *headerAuditor) auditObservations(resolved *ResolvedTarget, src string, stream []headerObservation) error {
	for _, obs := range stream {
		if obs.owner == "" {
			continue
		}
		if !obs.skipVisCheck && !resolved.allowsHeader(obs.absPath, obs.realPath) {
			return headerInclusionError(resolved, src, a.displayHeaderPath(obs.absPath, obs.display), obs.owner)
		}
		if obs.checkTrans && !resolved.allowsDirectHeader(obs.absPath, obs.realPath) {
			return transitiveInclusionError(resolved, src, obs.directSpec, obs.owner)
		}
	}
	return nil
}

func (a *headerAuditor) checkHeaderBoundaries(resolved *ResolvedTarget, src string, deps []string) error {
	if len(deps) == 0 || resolved == nil || resolved.Node == nil {
		return nil
	}
	pkgInfo := a.env.Packages[resolved.Node.PkgName].Info
	if pkgInfo == nil {
		return nil
	}
	workDir := pkgInfo.RecipeDir
	absSrc := cleanAbs(resolveWorkPath(workDir, src))
	owners := a.getHeaderOwners()
	srcOwner := a.crossPkgOwner(owners, resolved.Node.PkgName, absSrc)
	if srcOwner != "" && !a.hasDirectSourceDep(resolved.Node.PkgName, srcOwner) {
		srcOwner = ""
	}

	type resolvedDepHeader struct {
		absH  string
		realH string
		slash string
		owner string
	}
	resolvedDeps := make([]resolvedDepHeader, 0, len(deps))
	stream := make([]headerObservation, 0, len(deps))

	for _, dep := range deps {
		if strings.TrimSpace(dep) == "" {
			continue
		}
		absH := cleanAbs(resolveWorkPath(workDir, dep))
		if absH == "" || absH == absSrc {
			continue
		}
		realH := a.env.canonCache.realPath(absH)
		owner := a.crossPkgOwner(owners, resolved.Node.PkgName, absH)
		if srcOwner != "" && owner == srcOwner {
			owner = ""
		}
		resolvedDeps = append(resolvedDeps, resolvedDepHeader{
			absH:  absH,
			realH: realH,
			slash: filepath.ToSlash(absH),
			owner: owner,
		})
		stream = append(stream, headerObservation{
			absPath:  absH,
			realPath: realH,
			owner:    owner,
			display:  dep,
		})
	}

	if err := a.auditObservations(resolved, src, stream); err != nil {
		return err
	}

	if !a.isFirstPartyPkg(resolved.Node.PkgName) || a.isUpstreamGitSource(resolved.Node.PkgName, absSrc) {
		return nil
	}

	var directStream []headerObservation
	for _, inc := range parseDirectIncludes(absSrc) {
		if inc.guarded || (!inc.quoted && isStandardCHeader(inc.spec)) {
			continue
		}
		cleanSpec := filepath.ToSlash(filepath.Clean(inc.spec))
		if cleanSpec == "" || cleanSpec == "." {
			continue
		}
		var candLocal string
		if inc.quoted && absSrc != "" {
			candLocal = cleanAbs(filepath.Join(filepath.Dir(absSrc), inc.spec))
		}
		suffix := "/" + cleanSpec
		var firstCross *resolvedDepHeader
		allowedDirect := false
		for i := range resolvedDeps {
			dh := &resolvedDeps[i]
			if !((candLocal != "" && dh.absH == candLocal) || strings.HasSuffix(dh.slash, suffix) || dh.slash == cleanSpec) {
				continue
			}
			if dh.owner == "" || resolved.allowsDirectHeader(dh.absH, dh.realH) {
				allowedDirect = true
				break
			}
			if firstCross == nil {
				firstCross = dh
			}
		}
		if !allowedDirect && firstCross != nil {
			directStream = append(directStream, headerObservation{
				absPath:      firstCross.absH,
				realPath:     firstCross.realH,
				owner:        firstCross.owner,
				directSpec:   inc.spec,
				checkTrans:   true,
				skipVisCheck: true,
			})
		}
	}

	return a.auditObservations(resolved, src, directStream)
}

func (a *headerAuditor) checkStaticSourceIncludes(resolved *ResolvedTarget, src, sourceDir string) error {
	if resolved == nil || resolved.Node == nil || sourceDir == "" {
		return nil
	}
	node := resolved.Node
	if !a.isFirstPartyPkg(node.PkgName) {
		return nil
	}
	absSrc := cleanAbs(resolveWorkPath(sourceDir, src))
	if absSrc == "" || a.isUpstreamGitSource(node.PkgName, absSrc) {
		return nil
	}
	owners := a.getHeaderOwners()
	srcOwner := a.crossPkgOwner(owners, node.PkgName, absSrc)
	if srcOwner != "" && !a.hasDirectSourceDep(node.PkgName, srcOwner) {
		srcOwner = ""
	}
	bctx := a.env.Packages[node.PkgName].BuildCtx
	hasGenerated := len(api.BindTargetGenRules(node.Target)) > 0 || (bctx != nil && (api.BindBuildContextGenConfigHeader(bctx) || api.BindBuildContextHasGenerators(bctx)))

	var ownDirs []string
	for _, raw := range append(append([]string{}, node.Target.Includes()...), node.Target.PublicIncludes()...) {
		if strings.TrimSpace(raw) == "" || strings.HasPrefix(raw, api.BindBuildDirToken()) {
			continue
		}
		ownDirs = append(ownDirs, cleanAbs(resolvePkgPath(sourceDir, "", raw)))
	}

	matchAllowedSpec := func(list []allowedInclude, spec string) string {
		for _, inc := range list {
			if inc.isFile {
				if filepath.Base(inc.path) == spec && fs.FileExists(inc.path) {
					return inc.path
				}
				continue
			}
			cand := filepath.Join(inc.path, filepath.FromSlash(spec))
			if fs.FileExists(cand) && inc.matches(cleanAbs(cand)) {
				return cleanAbs(cand)
			}
		}
		return ""
	}

	var stream []headerObservation
	for _, inc := range parseDirectIncludes(absSrc) {
		if inc.guarded || (!inc.quoted && isStandardCHeader(inc.spec)) {
			continue
		}
		if inc.quoted {
			relCand := cleanAbs(filepath.Join(filepath.Dir(absSrc), inc.spec))
			if fs.FileExists(relCand) {
				candOwner := a.crossPkgOwner(owners, node.PkgName, relCand)
				if srcOwner != "" && candOwner == srcOwner {
					candOwner = ""
				}
				stream = append(stream, headerObservation{
					absPath:    relCand,
					realPath:   a.env.canonCache.realPath(relCand),
					owner:      candOwner,
					display:    inc.spec,
					directSpec: inc.spec,
					checkTrans: true,
				})
				continue
			}
		}

		foundOwn := false
		for _, d := range ownDirs {
			if d != "" && fs.FileExists(filepath.Join(d, filepath.FromSlash(inc.spec))) {
				foundOwn = true
				break
			}
		}
		if foundOwn || hasGenerated {
			continue
		}
		if matchAllowedSpec(resolved.DirectAllowedPublicIncludes, inc.spec) != "" {
			continue
		}
		if transHit := matchAllowedSpec(resolved.AllowedPublicIncludes, inc.spec); transHit != "" {
			stream = append(stream, headerObservation{
				absPath:      transHit,
				realPath:     a.env.canonCache.realPath(transHit),
				owner:        a.crossPkgOwner(owners, node.PkgName, transHit),
				directSpec:   inc.spec,
				checkTrans:   true,
				skipVisCheck: true,
			})
		}
	}

	return a.auditObservations(resolved, src, stream)
}

func (a *headerAuditor) isTargetlessAncestor(ownerPkg, childPkg string) bool {
	if ownerPkg == "" || childPkg == "" || ownerPkg == childPkg {
		return false
	}
	inMeta := false
	if a.env.Graph != nil {
		for _, n := range a.env.Graph.Nodes {
			if n.PkgName == ownerPkg {
				return false
			}
		}
		if a.env.Graph.PkgMeta != nil {
			_, inMeta = a.env.Graph.PkgMeta[ownerPkg]
		}
	}
	if !inMeta {
		if pkg := a.env.Packages[ownerPkg].Pkg; pkg != nil && api.BindPackageInfo(pkg).HasBuild {
			return false
		}
	}
	ownerDir := cleanAbs(a.env.Packages[ownerPkg].recipeDir())
	childDir := cleanAbs(a.env.Packages[childPkg].recipeDir())
	if ownerDir == "" || childDir == "" {
		return false
	}
	return hasPathPrefix(childDir, ownerDir)
}

func (a *headerAuditor) displayHeaderPath(absPath, fallback string) string {
	if a.env.RootDir != "" {
		rootAbs := cleanAbs(a.env.RootDir)
		if rel, err := filepath.Rel(rootAbs, absPath); err == nil {
			slash := filepath.ToSlash(rel)
			if slash != ".." && !strings.HasPrefix(slash, "../") {
				return slash
			}
		}
	}
	return filepath.ToSlash(fallback)
}

func cleanAbs(p string) string {
	if strings.TrimSpace(p) == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	return filepath.Clean(abs)
}

func evalCleanNearestAncestor(abs string) string {
	if abs == "" {
		return ""
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(real)
	}
	var tail []string
	cur := abs
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			out := filepath.Clean(real)
			for i := len(tail) - 1; i >= 0; i-- {
				out = filepath.Join(out, tail[i])
			}
			return out
		}
	}
}

func hasPathPrefix(path, prefix string) bool {
	if path == "" || prefix == "" {
		return false
	}
	if path == prefix {
		return true
	}
	if strings.HasSuffix(prefix, string(filepath.Separator)) {
		return strings.HasPrefix(path, prefix)
	}
	return strings.HasPrefix(path, prefix+string(filepath.Separator))
}

type BoundaryViolation struct {
	Kind    string
	Package string
	Target  string
	Message string
}

func CheckExistingBuildBoundaries(
	graph *BuildGraph,
	specs map[string]PackageSpec,
	rootDir string,
) []BoundaryViolation {
	if graph == nil {
		return nil
	}
	normalized := normalizePackageSpecs(graph, specs, api.Platform{})
	a := newHeaderAuditor(headerAuditEnv{
		Graph:      graph,
		Packages:   normalized,
		RootDir:    rootDir,
		canonCache: newPathCanonCache(),
	})

	var violations []BoundaryViolation
	seenMsg := make(map[string]bool)
	record := func(kind string, node *BuildNode, err error) {
		if err == nil {
			return
		}
		msg := err.Error()
		if seenMsg[msg] {
			return
		}
		seenMsg[msg] = true
		violations = append(violations, BoundaryViolation{
			Kind:    kind,
			Package: node.PkgName,
			Target:  node.FullName,
			Message: msg,
		})
	}

	for _, fullName := range graph.Order {
		node := graph.Nodes[fullName]
		if node == nil || node.Target == nil {
			continue
		}
		pkgInfo := a.env.Packages[node.PkgName].Info
		if pkgInfo == nil || pkgInfo.RecipeDir == "" {
			continue
		}
		hasBuildKey := pkgInfo.BuildDir != "" || pkgInfo.BuildKey != ""
		effBuildDir := ""
		buildDirExists := false
		if hasBuildKey {
			effBuildDir = pkgInfo.EffectiveBuildDir()
			buildDir := resolveWorkPath(pkgInfo.RecipeDir, effBuildDir)
			if info, err := os.Stat(buildDir); err == nil && info.IsDir() {
				buildDirExists = true
			}
		}

		resolved := &ResolvedTarget{
			Node: node,
		}
		a.populateHeaderBoundaries(node, resolved)

		if perr := a.checkTargetDeclaredPaths(resolved, pkgInfo.RecipeDir, effBuildDir); perr != nil {
			record("path-boundary", node, perr)
			continue
		}

		resolved.SourceFiles, _ = matchTargetSourceFiles(node.Target, pkgInfo.RecipeDir, effBuildDir, true)

		for _, src := range resolved.SourceFiles {
			checkedDepFile := false
			if buildDirExists {
				spec := a.env.Packages[node.PkgName]
				if objSub, err := objectPathForPackage(node.FullName, src, pkgInfo.RecipeDir, spec.SourceDir, effBuildDir); err == nil {
					objRel := pkgInfo.OutputPath(objSub)
					absDep := resolveWorkPath(pkgInfo.RecipeDir, objRel+".d")
					if deps, err := ParseDepFile(absDep); err == nil {
						checkedDepFile = true
						if herr := a.checkHeaderBoundaries(resolved, src, deps); herr != nil {
							record("header-boundary", node, herr)
						}
					}
				}
			}
			if !checkedDepFile {
				if herr := a.checkStaticSourceIncludes(resolved, src, pkgInfo.RecipeDir); herr != nil {
					record("header-boundary", node, herr)
				}
			}
		}
	}

	return violations
}
