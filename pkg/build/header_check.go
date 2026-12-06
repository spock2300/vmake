package build

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/internal/glob"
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
	c.mu.Lock()
	if hit, ok := c.real[abs]; ok {
		c.mu.Unlock()
		return hit
	}
	c.mu.Unlock()

	real := c.resolveWithDirCache(abs)
	c.mu.Lock()
	c.real[abs] = real
	c.mu.Unlock()
	return real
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
	c.mu.Lock()
	if hit, ok := c.dirs[dir]; ok {
		c.mu.Unlock()
		return hit
	}
	c.mu.Unlock()

	real := evalCleanNearestAncestor(dir)
	c.mu.Lock()
	c.dirs[dir] = real
	c.mu.Unlock()
	return real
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

type pkgDirEntry struct {
	dir     string
	pkgName string
}

type headerOwnerIndex struct {
	entries []pkgDirEntry
}

func (a *HeaderAuditor) getHeaderOwners() *headerOwnerIndex {
	a.headerOwnersOnce.Do(func() {
		a.headerOwners = a.buildHeaderOwnerIndex()
	})
	return a.headerOwners
}

func (a *HeaderAuditor) buildHeaderOwnerIndex() *headerOwnerIndex {
	type dirPkg struct {
		dir     string
		pkgName string
	}
	seen := make(map[dirPkg]bool)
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
			seen[dirPkg{dir: p, pkgName: pkgName}] = true
			if !onlyIfUnowned {
				hasPkgAtDir[p] = true
			}
		}
	}

	pkgNameSet := make(map[string]bool, len(a.env.Pkgs)+len(a.env.Packages)+len(a.env.WorkspaceDirs))
	for name := range a.env.WorkspaceDirs {
		pkgNameSet[name] = true
	}
	for name := range a.env.Pkgs {
		pkgNameSet[name] = true
	}
	for name := range a.env.Packages {
		pkgNameSet[name] = true
	}
	pkgNames := make([]string, 0, len(pkgNameSet))
	for name := range pkgNameSet {
		pkgNames = append(pkgNames, name)
	}
	sort.Strings(pkgNames)

	for _, name := range pkgNames {
		if name == "" {
			continue
		}
		if wsDir := a.env.WorkspaceDirs[name]; wsDir != "" {
			addEntry(name, wsDir, false)
		}
		if info := a.env.Pkgs[name]; info != nil {
			addEntry(name, info.SourceDir, false)
			if info.BuildDir != "" || info.BuildKey != "" {
				addEntry(name, resolveWorkPath(info.SourceDir, info.EffectiveBuildDir()), false)
			}
			if info.InstallDir != "" {
				addEntry(name, resolveWorkPath(info.SourceDir, info.InstallDir), false)
			}
		}
		if pkg := a.env.Packages[name]; pkg != nil {
			addEntry(name, pkg.RecipeDir(), false)
		}
		if srcDir := a.env.PackageSrcDirs[name]; srcDir != "" {
			addEntry(name, srcDir, false)
		}
		if bctx := a.env.BuildCtxs[name]; bctx != nil {
			addEntry(name, bctx.RecipeDir(), false)
			addEntry(name, bctx.SourceDir(), false)
			addEntry(name, bctx.BuildDir(), false)
			addEntry(name, bctx.InstallDir(), false)
		}
	}

	if a.env.RootDir != "" {
		for _, sub := range []string{".vmake_deps", ".vmake", "install", "build"} {
			addEntry("", filepath.Join(a.env.RootDir, sub), true)
		}
	}
	for _, wsDir := range a.env.WorkspaceDirs {
		if wsDir == "" {
			continue
		}
		for _, sub := range []string{".vmake_deps", ".vmake", "install"} {
			addEntry("", filepath.Join(wsDir, sub), true)
		}
	}

	entries := make([]pkgDirEntry, 0, len(seen))
	for dp := range seen {
		entries = append(entries, pkgDirEntry{dir: dp.dir, pkgName: dp.pkgName})
	}
	sort.Slice(entries, func(i, j int) bool {
		if len(entries[i].dir) != len(entries[j].dir) {
			return len(entries[i].dir) > len(entries[j].dir)
		}
		if entries[i].dir != entries[j].dir {
			return entries[i].dir < entries[j].dir
		}
		return entries[i].pkgName < entries[j].pkgName
	})
	return &headerOwnerIndex{entries: entries}
}

func (a *HeaderAuditor) pathVariants(abs string) []string {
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

func isGroupingUmbrellaTarget(t *api.Target) bool {
	if t == nil || t.Kind() != api.TargetVoid {
		return false
	}
	return t.BuildFunc() == nil &&
		len(t.Outputs()) == 0 &&
		len(t.ProvidedLibs()) == 0 &&
		len(t.PublicIncludes()) == 0
}

func (a *HeaderAuditor) isFirstPartyPkg(pkgName string) bool {
	if a.env.Graph != nil && a.env.Graph.PkgMeta != nil {
		if meta, ok := a.env.Graph.PkgMeta[pkgName]; ok {
			return meta.IsFirstParty()
		}
	}
	return true
}

func (a *HeaderAuditor) populateHeaderBoundaries(node *BuildNode, resolved *ResolvedTarget) {
	resolved.DeclaredDepPkgs = make(map[string]bool)
	resolved.DirectDepPkgs = make(map[string]bool)
	if a.env.Graph == nil || node == nil {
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
		if depPkg := a.env.Pkgs[depPkgName]; depPkg != nil {
			if strings.HasPrefix(pubInc, api.BindBuildDirToken()) && depPkg.BuildDir == "" && depPkg.BuildKey == "" {
				return ""
			}
			return depPkg.ResolvePath(pubInc)
		}
		if srcDir := a.pkgSourceDir(depPkgName); srcDir != "" && !strings.HasPrefix(pubInc, api.BindBuildDirToken()) {
			return resolvePkgPath(srcDir, "", pubInc)
		}
		return ""
	}

	for _, depPkgName := range node.DeclaredDepPkgs {
		if depPkgName == "" || depPkgName == node.PkgName {
			continue
		}
		resolved.DeclaredDepPkgs[depPkgName] = true
		unmaterialized := a.env.Graph.PkgMeta[depPkgName].Unmaterialized
		if unmaterialized {
			resolved.DirectDepPkgs[depPkgName] = true
		}
		if depPkg := a.env.Pkgs[depPkgName]; depPkg != nil && depPkg.InstallDir != "" {
			incDir := filepath.Join(depPkg.InstallDir, "include")
			appendAllowed(incDir, nil)
			if unmaterialized {
				appendDirectAllowed(incDir, nil)
			}
		}
	}

	collectNodeIncludes := func(depNode *BuildNode, emit func(string, []string)) {
		if depNode == nil || depNode.Target == nil {
			return
		}
		for _, pubInc := range depNode.Target.PublicIncludes() {
			if strings.TrimSpace(pubInc) == "" {
				continue
			}
			rules := depNode.Target.IncludeRule(pubInc)
			resolvedInc := resolveDepNodeInclude(depNode.PkgName, pubInc)
			if resolvedInc != "" {
				emit(resolvedInc, rules)
			}
			if srcDir := a.pkgUpstreamSrcDir(depNode.PkgName); srcDir != "" {
				if !filepath.IsAbs(pubInc) && !strings.HasPrefix(pubInc, api.BindBuildDirToken()) {
					srcAlt := filepath.Join(srcDir, pubInc)
					if cleanAbs(srcAlt) != cleanAbs(resolvedInc) {
						emit(srcAlt, rules)
					}
				}
			}
		}
		if depPkg := a.env.Pkgs[depNode.PkgName]; depPkg != nil && depPkg.InstallDir != "" {
			emit(filepath.Join(depPkg.InstallDir, "include"), nil)
		}
	}

	walkDeps := func(seeds []string, pkgSet map[string]bool, emit func(string, []string), expand func(*BuildNode) []string) {
		visited := map[string]bool{node.FullName: true}
		queue := append([]string{}, seeds...)
		for i := 0; i < len(queue); i++ {
			depName := queue[i]
			if visited[depName] {
				continue
			}
			visited[depName] = true
			depNode := a.env.Graph.Nodes[depName]
			if depNode == nil {
				continue
			}
			if depNode.PkgName != node.PkgName {
				pkgSet[depNode.PkgName] = true
			}
			collectNodeIncludes(depNode, emit)
			queue = append(queue, expand(depNode)...)
		}
	}

	walkDeps(node.Deps, resolved.DeclaredDepPkgs, appendAllowed, func(depNode *BuildNode) []string {
		return depNode.Deps
	})
	walkDeps(node.DirectDeps, resolved.DirectDepPkgs, appendDirectAllowed, func(depNode *BuildNode) []string {
		if depNode.PkgName == node.PkgName || isGroupingUmbrellaTarget(depNode.Target) {
			return depNode.DirectDeps
		}
		return nil
	})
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
		if inc.matches(absHeader) || (realHeader != "" && realHeader != absHeader && inc.matches(realHeader)) {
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
		if inc.isFile || len(inc.rules) > 0 {
			continue
		}
		if hasPathPrefix(absDir, inc.path) || (inc.realPath != "" && hasPathPrefix(absDir, inc.realPath)) {
			return true
		}
		if realDir != "" && realDir != absDir && (hasPathPrefix(realDir, inc.path) || (inc.realPath != "" && hasPathPrefix(realDir, inc.realPath))) {
			return true
		}
	}
	return false
}

func (a *HeaderAuditor) crossPkgOwner(owners *headerOwnerIndex, currentPkg, absPath string) string {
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

func (a *HeaderAuditor) checkTargetDeclaredPaths(resolved *ResolvedTarget, sourceDir, buildDir string) error {
	if resolved == nil || resolved.Node == nil || resolved.Node.Target == nil || sourceDir == "" {
		return nil
	}
	node := resolved.Node
	if !a.isFirstPartyPkg(node.PkgName) {
		return nil
	}
	owners := a.getHeaderOwners()
	t := node.Target

	for _, raw := range t.Files() {
		if strings.TrimSpace(raw) == "" || strings.HasPrefix(raw, api.BindBuildDirToken()) {
			continue
		}
		abs := cleanAbs(resolvePkgPath(sourceDir, buildDir, stripGlobBase(raw)))
		if owner := a.crossPkgOwner(owners, node.PkgName, abs); owner != "" {
			return fmt.Errorf(
				"cross-package source path: target %s AddFiles(%q) points into package %q",
				node.FullName, raw, owner,
			)
		}
	}

	if prebuilt := t.Prebuilt(); strings.TrimSpace(prebuilt) != "" && !strings.HasPrefix(prebuilt, api.BindBuildDirToken()) {
		abs := cleanAbs(resolvePkgPath(sourceDir, buildDir, prebuilt))
		if owner := a.crossPkgOwner(owners, node.PkgName, abs); owner != "" {
			return fmt.Errorf(
				"cross-package prebuilt path: target %s SetPrebuilt(%q) points into package %q",
				node.FullName, prebuilt, owner,
			)
		}
	}

	for _, raw := range t.PublicIncludes() {
		if strings.TrimSpace(raw) == "" || strings.HasPrefix(raw, api.BindBuildDirToken()) {
			continue
		}
		abs := cleanAbs(resolvePkgPath(sourceDir, buildDir, raw))
		if owner := a.crossPkgOwner(owners, node.PkgName, abs); owner != "" {
			return fmt.Errorf(
				"cross-package public include: target %s AddPublicIncludes(%q) points into package %q",
				node.FullName, raw, owner,
			)
		}
	}

	for _, raw := range t.Includes() {
		if strings.TrimSpace(raw) == "" || strings.HasPrefix(raw, api.BindBuildDirToken()) {
			continue
		}
		abs := cleanAbs(resolvePkgPath(sourceDir, buildDir, raw))
		owner := a.crossPkgOwner(owners, node.PkgName, abs)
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

	for _, raw := range t.Inputs() {
		if strings.TrimSpace(raw) == "" || strings.HasPrefix(raw, api.BindBuildDirToken()) || strings.HasPrefix(raw, api.BindTargetOutputTokenPrefix()) {
			continue
		}
		if hasGlobMeta(raw) {
			if filepath.IsAbs(raw) || strings.HasPrefix(filepath.ToSlash(raw), "/") {
				return fmt.Errorf(
					"target %s: AddInputs(%q): wildcards are only allowed for relative paths inside SourceDir()",
					node.FullName, raw,
				)
			}
			if isParentRelative(raw) {
				return fmt.Errorf(
					"target %s: AddInputs(%q): wildcard pattern cannot escape SourceDir()",
					node.FullName, raw,
				)
			}
			continue
		}
		if !isParentRelative(raw) {
			continue
		}
		abs := cleanAbs(resolvePkgPath(sourceDir, buildDir, raw))
		if owner := a.crossPkgOwner(owners, node.PkgName, abs); owner != "" {
			return fmt.Errorf(
				"cross-package relative input: target %s AddInputs(%q) escapes into package %q (use DepOutput, DepSrcDir, or DepPackageDir instead of ../)",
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
			if len(arg) < 3 {
				continue
			}
			if arg[0] == '"' {
				if end := strings.IndexByte(arg[1:], '"'); end > 0 {
					out = append(out, directInclude{
						spec:    arg[1 : 1+end],
						quoted:  true,
						guarded: ifDepth > 0,
					})
				}
			} else if arg[0] == '<' {
				if end := strings.IndexByte(arg[1:], '>'); end > 0 {
					out = append(out, directInclude{
						spec:    arg[1 : 1+end],
						quoted:  false,
						guarded: ifDepth > 0,
					})
				}
			}
		}
	}
	return out
}

func (a *HeaderAuditor) pkgUpstreamSrcDir(pkgName string) string {
	if srcDir := a.env.PackageSrcDirs[pkgName]; srcDir != "" {
		return srcDir
	}
	if bctx := a.env.BuildCtxs[pkgName]; bctx != nil {
		if srcDir := bctx.SourceDir(); srcDir != "" && srcDir != bctx.RecipeDir() {
			return srcDir
		}
	}
	return ""
}

func (a *HeaderAuditor) isUpstreamGitSource(pkgName, absSrc string) bool {
	upstream := cleanAbs(a.pkgUpstreamSrcDir(pkgName))
	if upstream == "" {
		return false
	}
	srcDir := cleanAbs(a.pkgSourceDir(pkgName))
	if upstream == srcDir {
		return false
	}
	return hasPathPrefix(absSrc, upstream)
}

// headerObservation is a single normalized header inclusion candidate produced
// by either depfile discovery or static #include scanning.
type headerObservation struct {
	absPath       string
	realPath      string
	owner         string
	display       string // fallback display path for headerInclusionError
	directSpec    string // non-empty when directly included by the source file
	checkTrans    bool   // enforce direct-dep rule in addition to public visibility
	skipVisCheck  bool   // already validated as publicly allowed
}

func (a *HeaderAuditor) auditObservation(resolved *ResolvedTarget, src string, obs headerObservation) error {
	if obs.owner == "" {
		return nil
	}
	if !obs.skipVisCheck && !resolved.allowsHeader(obs.absPath, obs.realPath) {
		return headerInclusionError(resolved, src, a.displayHeaderPath(obs.absPath, obs.display), obs.owner)
	}
	if obs.checkTrans && !resolved.allowsDirectHeader(obs.absPath, obs.realPath) {
		return transitiveInclusionError(resolved, src, obs.directSpec, obs.owner)
	}
	return nil
}

func (a *HeaderAuditor) auditObservations(resolved *ResolvedTarget, src string, stream []headerObservation) error {
	for _, obs := range stream {
		if err := a.auditObservation(resolved, src, obs); err != nil {
			return err
		}
	}
	return nil
}

func (a *HeaderAuditor) checkHeaderBoundaries(resolved *ResolvedTarget, src string, deps []string) error {
	if len(deps) == 0 || resolved == nil || resolved.Node == nil {
		return nil
	}
	pkgInfo := a.env.Pkgs[resolved.Node.PkgName]
	if pkgInfo == nil {
		return nil
	}
	workDir := pkgInfo.SourceDir
	absSrc := cleanAbs(resolveWorkPath(workDir, src))
	owners := a.getHeaderOwners()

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

func (a *HeaderAuditor) checkStaticSourceIncludes(resolved *ResolvedTarget, src, sourceDir string) error {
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
	bctx := a.env.BuildCtxs[node.PkgName]
	hasGenerated := len(node.Target.GenRules()) > 0 || (bctx != nil && (bctx.GenConfigHeader() || api.BindBuildContextHasGenerators(bctx)))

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
				stream = append(stream, headerObservation{
					absPath:    relCand,
					realPath:   a.env.canonCache.realPath(relCand),
					owner:      a.crossPkgOwner(owners, node.PkgName, relCand),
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

func (a *HeaderAuditor) pkgSourceDir(pkgName string) string {
	if info := a.env.Pkgs[pkgName]; info != nil && info.SourceDir != "" {
		return info.SourceDir
	}
	if dir := a.env.WorkspaceDirs[pkgName]; dir != "" {
		return dir
	}
	if bctx := a.env.BuildCtxs[pkgName]; bctx != nil {
		if dir := bctx.RecipeDir(); dir != "" {
			return dir
		}
		if dir := bctx.SourceDir(); dir != "" {
			return dir
		}
	}
	if pkg := a.env.Packages[pkgName]; pkg != nil && pkg.RecipeDir() != "" {
		return pkg.RecipeDir()
	}
	return ""
}

func (a *HeaderAuditor) isTargetlessAncestor(ownerPkg, childPkg string) bool {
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
		if pkg := a.env.Packages[ownerPkg]; pkg != nil && api.BindPackageHasBuildFuncs(pkg) {
			return false
		}
	}
	ownerDir := cleanAbs(a.pkgSourceDir(ownerPkg))
	childDir := cleanAbs(a.pkgSourceDir(childPkg))
	if ownerDir == "" || childDir == "" {
		return false
	}
	return hasPathPrefix(childDir, ownerDir)
}

func (a *HeaderAuditor) displayHeaderPath(absPath, fallback string) string {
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
	layouts map[string]*PackageLayout,
	packages map[string]*api.Package,
	workspaceDirs map[string]string,
	rootDir string,
) []BoundaryViolation {
	if graph == nil {
		return nil
	}
	if packages == nil {
		packages = make(map[string]*api.Package)
	}
	pkgs := make(map[string]*PkgInfo, len(layouts)+len(workspaceDirs))
	for name, layout := range layouts {
		if layout == nil || layout.Dirs.SourceDir == "" {
			continue
		}
		pkgs[name] = layout.PkgInfo()
	}
	for name, dir := range workspaceDirs {
		if dir != "" && pkgs[name] == nil {
			pkgs[name] = &PkgInfo{
				PkgDirs: api.PkgDirs{SourceDir: dir},
			}
		}
	}
	for name, pkg := range packages {
		if pkg != nil && pkg.RecipeDir() != "" && pkgs[name] == nil {
			pkgs[name] = &PkgInfo{
				PkgDirs: api.PkgDirs{SourceDir: pkg.RecipeDir()},
			}
		}
	}

	a := NewHeaderAuditor(HeaderAuditEnv{
		Graph:         graph,
		Pkgs:          pkgs,
		Packages:      packages,
		WorkspaceDirs: workspaceDirs,
		RootDir:       rootDir,
		canonCache:    newPathCanonCache(),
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
		pkgInfo := a.env.Pkgs[node.PkgName]
		if pkgInfo == nil || pkgInfo.SourceDir == "" {
			continue
		}
		hasBuildKey := pkgInfo.BuildDir != "" || pkgInfo.BuildKey != ""
		effBuildDir := ""
		buildDirExists := false
		if hasBuildKey {
			effBuildDir = pkgInfo.EffectiveBuildDir()
			buildDir := resolveWorkPath(pkgInfo.SourceDir, effBuildDir)
			if info, err := os.Stat(buildDir); err == nil && info.IsDir() {
				buildDirExists = true
			}
		}

		resolved := &ResolvedTarget{
			Node: node,
		}
		a.populateHeaderBoundaries(node, resolved)

		if perr := a.checkTargetDeclaredPaths(resolved, pkgInfo.SourceDir, effBuildDir); perr != nil {
			record("path-boundary", node, perr)
			continue
		}

		excludes := node.Target.ExcludedFiles()
		for _, rawPattern := range node.Target.Files() {
			if strings.HasPrefix(rawPattern, api.BindBuildDirToken()) && !hasBuildKey {
				continue
			}
			pattern := rawPattern
			if hasBuildKey {
				pattern = expandBuildDirToken(effBuildDir, rawPattern)
			}
			files, err := glob.Match(pattern, pkgInfo.SourceDir)
			if err != nil {
				continue
			}
			for _, f := range files {
				if !matchesAny(f, excludes) {
					resolved.SourceFiles = append(resolved.SourceFiles, f)
				}
			}
		}
		resolved.SourceFiles = unique(resolved.SourceFiles)

		for _, src := range resolved.SourceFiles {
			checkedDepFile := false
			if buildDirExists {
				if objSub, err := objectPath(node.FullName, src, pkgInfo.SourceDir); err == nil {
					objRel := pkgInfo.OutputPath(objSub)
					absDep := resolveWorkPath(pkgInfo.SourceDir, objRel+".d")
					if deps, err := ParseDepFile(absDep); err == nil {
						checkedDepFile = true
						if herr := a.checkHeaderBoundaries(resolved, src, deps); herr != nil {
							record("header-boundary", node, herr)
						}
					}
				}
			}
			if !checkedDepFile {
				if herr := a.checkStaticSourceIncludes(resolved, src, pkgInfo.SourceDir); herr != nil {
					record("header-boundary", node, herr)
				}
			}
		}
	}

	return violations
}
