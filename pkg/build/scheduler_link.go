package build

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/spock2300/vmake/internal/envsig"
	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/internal/glob"
	"github.com/spock2300/vmake/internal/scriptcall"
	"github.com/spock2300/vmake/pkg/api"
	vlog "github.com/spock2300/vmake/pkg/log"
)

func (s *Scheduler) finalizeTarget(resolved *ResolvedTarget, pkgInfo *PkgInfo, objs []string) (actionRan bool, err error) {
	if err := s.ctx.Err(); err != nil {
		return false, err
	}
	target := resolved.Node.Target
	if len(api.BindTargetPostLinkDeps(target)) > 0 && len(api.BindTargetPostLinkSteps(target)) == 0 {
		return false, fmt.Errorf("target %s: AddPostLinkDeps requires at least one post-link step (use AddInputs/AddOutputs for TargetVoid incremental tracking)", resolved.Node.FullName)
	}
	if actions := api.BindTargetExternalActions(target); len(actions) > 0 {
		return s.finalizeExternalActions(resolved, pkgInfo, actions)
	}
	if target.Kind() == api.TargetVoid {
		hasInputs := len(target.Inputs()) > 0
		hasOutputs := len(api.BindTargetVoidOutputs(target)) > 0 || len(api.BindTargetPostLinkOutputs(target)) > 0
		if (hasInputs && hasOutputs) || (api.BindTargetHasExplicitInputs(target) && !hasOutputs) {
			return s.finalizeIncrementalVoid(resolved, pkgInfo, nil)
		}
		if err := s.buildVoidTarget(resolved); err != nil {
			return false, err
		}
		if err := s.postLink(resolved); err != nil {
			return false, err
		}
		if err := s.ctx.Err(); err != nil {
			return false, err
		}
		if err := verifyVoidOutputs(target, pkgInfo); err != nil {
			return false, err
		}
		if err := verifyPostLinkOutputs(target, pkgInfo, resolved.OutputPath); err != nil {
			return false, err
		}
		return true, nil
	}
	prof := s.profileFor(resolved.Node.PkgName)
	action, err := s.planLink(resolved, objs)
	if err != nil {
		return false, err
	}
	prebuilt := target.Prebuilt() != ""
	if prebuilt && runtime.GOOS == "windows" {
		// A generator can replace the bytes while preserving size and mtime.
		// Windows has no change-time key in the per-scheduler hash cache.
		s.hashes.evict(action.WorkDir, action.Commands[0].Args[:1])
	}
	upToDate, _, err := s.runPlannedAction(s.ctx, action, func(ctx context.Context) ([]string, error) {
		if s.stats != nil {
			s.stats.RecordLink(resolved.Node.FullName)
		}
		if prebuilt {
			if err := realizePrebuilt(action.WorkDir, action.Commands[0]); err != nil {
				return nil, err
			}
		} else {
			vlog.Info("  LINK %s", filepath.Base(resolved.OutputPath))
			if err := prof.linker.execute(ctx, action.Commands[0], resolved.OutputPath, pkgInfo.RecipeDir, resolved.Node.Target.Kind() == api.TargetStatic); err != nil {
				return nil, err
			}
		}
		if err := s.runPostLinkCommands(ctx, prof, action.Commands[1:], resolved); err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, nil
	})
	if err != nil {
		return false, err
	}
	if err := s.ctx.Err(); err != nil {
		return false, err
	}
	if pkgInfo.StagingDir != "" {
		if err := s.publishTarget(resolved, pkgInfo, resolved.Placement, !upToDate); err != nil {
			return false, err
		}
	}
	return !upToDate, nil
}

func verifyVoidOutputs(target *api.Target, pkgInfo *PkgInfo) error {
	if pkgInfo == nil {
		return nil
	}
	for _, raw := range api.BindTargetVoidOutputs(target) {
		path := pkgInfo.ResolveOutputPath(raw)
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("declared void output %s: %w", path, err)
		}
		if !info.Mode().IsRegular() && !info.IsDir() {
			return fmt.Errorf("declared void output is not a regular file or directory: %s", path)
		}
	}
	return nil
}

func verifyPostLinkOutputs(target *api.Target, pkgInfo *PkgInfo, outputPath string) error {
	buildDir := ""
	if outputPath != "" {
		buildDir = filepath.Dir(resolveWorkPath(pkgInfo.RecipeDir, outputPath))
	}
	for _, tmpl := range api.BindTargetPostLinkOutputs(target) {
		path := resolvePostLinkOutputPath(tmpl, pkgInfo.RecipeDir, buildDir, outputPath)
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("post-link output %s: %w", path, err)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("post-link output is not a regular file: %s", path)
		}
	}
	return nil
}

func hasGlobMeta(p string) bool {
	return strings.ContainsAny(p, "*?[")
}

func (s *Scheduler) isAnyBuildProductPath(workDir, p string) bool {
	abs, err := filepath.Abs(resolveWorkPath(workDir, p))
	if err != nil {
		return false
	}
	clean := filepath.Clean(abs)
	for _, spec := range s.packages {
		if spec.Info == nil {
			continue
		}
		if buildProductPath(spec.Info, spec.Info.RecipeDir, clean) {
			return true
		}
	}
	return false
}

func (s *Scheduler) resolveTargetOutputTokenPath(raw string) (string, error) {
	pkgName, targetName, outputName, ok := parseTargetOutputToken(raw)
	if !ok {
		return raw, nil
	}
	fullName := pkgName + ":" + targetName
	var node *BuildNode
	if s.graph != nil {
		node = s.graph.Nodes[fullName]
	}
	if node == nil || node.Target == nil {
		return "", fmt.Errorf("target output token %q: target %s not found in build graph", raw, fullName)
	}
	pkgInfo := s.pkgInfo(pkgName)
	if pkgInfo == nil {
		return "", fmt.Errorf("target output token %q: package %s has no build info", raw, pkgName)
	}
	resolved, err := ResolveTargetOutputPath(node.Target, outputName, pkgInfo.RecipeDir, pkgInfo.EffectiveBuildDir(), s.targetOS(pkgName))
	if err != nil {
		return "", fmt.Errorf("target output token %q: %w", raw, err)
	}
	return resolved, nil
}

func (s *Scheduler) expandTargetInput(buildDir, raw string) (string, error) {
	if strings.HasPrefix(raw, api.BindTargetOutputTokenPrefix()) {
		return s.resolveTargetOutputTokenPath(raw)
	}
	return expandBuildDirToken(buildDir, raw), nil
}

func (s *Scheduler) populateScriptActionMeta(action *plannedAction, spec PackageSpec, target *api.Target, sourceDir string) error {
	if !spec.CompilerIndependent {
		var statInputs []string
		for _, in := range action.Inputs {
			if s.isAnyBuildProductPath(sourceDir, in) {
				statInputs = append(statInputs, in)
			}
		}
		action.StatInputs = unique(statInputs)
	}
	if spec.Pkg != nil {
		action.ScriptDigest = api.BindPackageInfo(spec.Pkg).ScriptDigest
	}
	var err error
	action.ActionInputsDigest, err = canonicalActionInputsDigest(api.BindTargetActionInputs(target))
	return err
}

func ensureOutputParentDirs(label string, paths []string, resolve func(string) string) error {
	for _, raw := range paths {
		parent := filepath.Dir(resolve(raw))
		if parent != "" && parent != "." {
			if err := os.MkdirAll(parent, 0755); err != nil {
				return fmt.Errorf("create %s %s: %w", label, parent, err)
			}
		}
	}
	return nil
}

func allowedPackageInputGlobRoots(graph *BuildGraph, packages map[string]PackageSpec, pkgName string, declaredDeps map[string]bool) []string {
	var roots []string
	addRoot := func(dir string) {
		if dir == "" {
			return
		}
		if abs, err := filepath.Abs(dir); err == nil {
			cleaned := filepath.Clean(abs)
			for _, existing := range roots {
				if existing == cleaned {
					return
				}
			}
			roots = append(roots, cleaned)
		}
	}
	spec := packages[pkgName]
	if spec.Info != nil {
		addRoot(spec.Info.RecipeDir)
	}
	addRoot(spec.SourceDir)
	for depPkg := range declaredDeps {
		depSpec := packages[depPkg]
		if depSpec.Info != nil {
			addRoot(depSpec.Info.RecipeDir)
		}
		addRoot(depSpec.SourceDir)
	}
	if graph != nil && graph.PkgMeta != nil {
		for _, srcDep := range graph.PkgMeta[pkgName].SourceDeps {
			depSpec := packages[srcDep]
			if depSpec.Info != nil {
				addRoot(depSpec.Info.RecipeDir)
			}
			addRoot(depSpec.SourceDir)
		}
	}
	return roots
}

func (s *Scheduler) allowedInputGlobRoots(pkgName string, declaredDeps map[string]bool) []string {
	return allowedPackageInputGlobRoots(s.graph, s.packages, pkgName, declaredDeps)
}

func globStaticPrefix(pattern string) string {
	slashed := filepath.ToSlash(pattern)
	parts := strings.Split(slashed, "/")
	prefixLen := 0
	for prefixLen < len(parts) && !strings.ContainsAny(parts[prefixLen], "*?[") {
		prefixLen++
	}
	prefix := strings.Join(parts[:prefixLen], "/")
	if prefix == "" || strings.HasSuffix(prefix, ":") {
		prefix += "/"
	}
	return filepath.Clean(filepath.FromSlash(prefix))
}

func matchAllowedGlobRoot(pattern string, allowedRoots []string) string {
	prefix := globStaticPrefix(pattern)
	for _, root := range allowedRoots {
		if hasPathPrefix(prefix, root) {
			return root
		}
	}
	return ""
}

func (s *Scheduler) expandTargetInputs(targetName, pkgName string, declaredDeps map[string]bool, rawInputs []string, pkgInfo *PkgInfo) ([]string, error) {
	buildDir := pkgInfo.EffectiveBuildDir()
	sourceDir := pkgInfo.RecipeDir
	absSourceDir, err := filepath.Abs(sourceDir)
	if err != nil {
		return nil, err
	}
	absSourceDir = filepath.Clean(absSourceDir)
	allowedRoots := s.allowedInputGlobRoots(pkgName, declaredDeps)

	var inputs []string
	for _, raw := range rawInputs {
		if strings.HasPrefix(raw, api.BindTargetOutputTokenPrefix()) {
			resolvedIn, err := s.resolveTargetOutputTokenPath(raw)
			if err != nil {
				return nil, err
			}
			inputs = append(inputs, resolvedIn)
			continue
		}
		expanded := expandBuildDirToken(buildDir, raw)
		if !hasGlobMeta(expanded) {
			inputs = append(inputs, expanded)
			continue
		}
		if strings.HasPrefix(raw, api.BindBuildDirToken()) {
			return nil, fmt.Errorf("target %s: AddInputs(%q): wildcards are only allowed for paths inside RecipeDir(), SourceDir(), or DepSourceDir()", targetName, raw)
		}
		if filepath.IsAbs(expanded) || strings.HasPrefix(filepath.ToSlash(expanded), "/") {
			allowedRoot := matchAllowedGlobRoot(expanded, allowedRoots)
			if allowedRoot == "" {
				return nil, fmt.Errorf("target %s: AddInputs(%q): wildcards are only allowed for paths inside RecipeDir(), SourceDir(), or DepSourceDir()", targetName, raw)
			}
			matches, err := glob.Match(expanded, allowedRoot)
			if err != nil {
				return nil, fmt.Errorf("target %s: AddInputs(%q): %w", targetName, raw, err)
			}
			if len(matches) == 0 {
				return nil, fmt.Errorf("target %s: AddInputs(%q) matched no files in %s", targetName, raw, allowedRoot)
			}
			sort.Strings(matches)
			for _, m := range matches {
				absMatch, err := filepath.Abs(resolveWorkPath(allowedRoot, m))
				if err != nil {
					return nil, fmt.Errorf("target %s: AddInputs(%q): %w", targetName, raw, err)
				}
				absMatch = filepath.Clean(absMatch)
				if !hasPathPrefix(absMatch, allowedRoot) {
					return nil, fmt.Errorf("target %s: AddInputs(%q): matched path %q escapes %s", targetName, raw, m, allowedRoot)
				}
				inputs = append(inputs, absMatch)
			}
			continue
		}
		cleaned := path.Clean(filepath.ToSlash(expanded))
		if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains("/"+cleaned+"/", "/../") {
			return nil, fmt.Errorf("target %s: AddInputs(%q): wildcard pattern cannot escape RecipeDir()", targetName, raw)
		}
		matches, err := glob.Match(cleaned, sourceDir)
		if err != nil {
			return nil, fmt.Errorf("target %s: AddInputs(%q): %w", targetName, raw, err)
		}
		if len(matches) == 0 {
			return nil, fmt.Errorf("target %s: AddInputs(%q) matched no files in %s", targetName, raw, sourceDir)
		}
		sort.Strings(matches)
		for _, m := range matches {
			absMatch, err := filepath.Abs(resolveWorkPath(sourceDir, m))
			if err != nil {
				return nil, fmt.Errorf("target %s: AddInputs(%q): %w", targetName, raw, err)
			}
			absMatch = filepath.Clean(absMatch)
			if !hasPathPrefix(absMatch, absSourceDir) {
				return nil, fmt.Errorf("target %s: AddInputs(%q): matched path %q escapes RecipeDir()", targetName, raw, m)
			}
			inputs = append(inputs, m)
		}
	}
	return unique(inputs), nil
}

func (s *Scheduler) finalizeIncrementalVoid(resolved *ResolvedTarget, pkgInfo *PkgInfo, externalOutputs []string) (bool, error) {
	target := resolved.Node.Target
	hasVoidOutputs := len(api.BindTargetVoidOutputs(target)) > 0 || len(api.BindTargetPostLinkOutputs(target)) > 0
	if externalOutputs == nil && (len(target.Inputs()) == 0 || !hasVoidOutputs) {
		return false, fmt.Errorf("target %s: TargetVoid incremental tracking requires both AddInputs and AddOutputs", resolved.Node.FullName)
	}
	buildDir := pkgInfo.EffectiveBuildDir()
	inputs, err := s.expandTargetInputs(resolved.Node.FullName, resolved.Node.PkgName, resolved.DeclaredDepPkgs, target.Inputs(), pkgInfo)
	if err != nil {
		return false, err
	}
	inputs = append(inputs, externalOutputs...)
	for _, dep := range api.BindTargetPostLinkDeps(target) {
		resolvedDep, err := s.expandTargetInput(buildDir, dep)
		if err != nil {
			return false, err
		}
		inputs = append(inputs, resolvedDep)
	}
	inputs = unique(inputs)
	spec := s.packages[resolved.Node.PkgName]
	envKeys := envsig.Allowed
	if spec.CompilerIndependent {
		envKeys = envsig.AssemblyAllowed
	}
	var outputs []string
	for _, out := range api.BindTargetVoidOutputs(target) {
		outputs = append(outputs, pkgInfo.ResolveOutputPath(out))
	}
	outputs = append(outputs, postLinkOutputPaths(target, pkgInfo.RecipeDir, resolved.OutputPath)...)

	prof := s.profileFor(resolved.Node.PkgName)
	postCommands, err := s.postLinkCommands(prof, target, pkgInfo.RecipeDir, resolved.OutputPath)
	if err != nil {
		return false, err
	}
	env, err := digestValue(filteredActionEnvironment(prof.toolchainEnv(), envKeys))
	if err != nil {
		return false, err
	}
	tools := prof.toolIdentity()
	if !spec.Host && !spec.CompilerIndependent && api.BindTargetBuildFunc(target) != nil {
		tools, err = prof.incrementalVoidIdentity()
		if err != nil {
			return false, err
		}
	}
	action := &plannedAction{
		Kind:            "void",
		Target:          resolved.Node.FullName,
		WorkDir:         pkgInfo.RecipeDir,
		TargetOS:        s.targetOS(resolved.Node.PkgName),
		Tools:           tools,
		Environment:     env,
		Commands:        postCommands,
		Inputs:          inputs,
		SignatureInputs: append([]string{}, inputs...),
		Outputs:         outputs,
		RecordPath:      resolveWorkPath(pkgInfo.RecipeDir, pkgInfo.OutputPath(filepath.Join("state", pathKey(target.Name())+".void.json"))),
	}
	if err := s.populateScriptActionMeta(action, spec, target, pkgInfo.RecipeDir); err != nil {
		return false, err
	}
	upToDate, _, err := s.runPlannedAction(s.ctx, action, func(ctx context.Context) ([]string, error) {
		if err := s.buildVoidTarget(resolved); err != nil {
			return nil, err
		}
		if err := s.runPostLinkCommands(ctx, prof, postCommands, resolved); err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := verifyPostLinkOutputs(target, pkgInfo, resolved.OutputPath); err != nil {
			return nil, err
		}
		return nil, nil
	})
	return !upToDate && err == nil, err
}

func realizePrebuilt(workDir string, cmd commandSpec) error {
	src := cmd.Args[0] // already resolved by planLink
	dst := resolveWorkPath(workDir, cmd.Args[1])
	if rel, err := filepath.Rel(src, dst); err == nil && rel == "." {
		return fmt.Errorf("prebuilt source and output must differ: %s", src)
	}
	info, err := statRegularFile(src)
	if err != nil {
		return fmt.Errorf("prebuilt source %s: %w", src, err)
	}
	vlog.Info("  PREBUILT %s", filepath.Base(dst))
	switch cmd.Program {
	case "symlink":
		absolute, err := filepath.Abs(src)
		if err != nil {
			return err
		}
		if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
			return err
		}
		return fs.EnsureSymlink(dst, absolute)
	case "copy":
		return copyPrebuilt(src, dst, info.Mode())
	default:
		return fmt.Errorf("unknown prebuilt operation %q", cmd.Program)
	}
}

// Publish only a complete copy. Renaming the staged file also replaces an old
// symlink itself without opening or modifying its target.
func copyPrebuilt(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	staged, err := os.CreateTemp(filepath.Dir(dst), ".prebuilt-*.tmp")
	if err != nil {
		return err
	}
	name := staged.Name()
	defer os.Remove(name)
	if runtime.GOOS == "windows" {
		mode |= 0200 // A generated output must remain replaceable on Windows.
	}
	_, err = io.Copy(staged, in)
	if err == nil {
		err = staged.Chmod(mode)
	}
	closeErr := staged.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return fs.RenameRetry(name, dst)
}

func (s *Scheduler) buildVoidTarget(resolved *ResolvedTarget) (err error) {
	defer scriptcall.Recover(&err)
	fn := api.BindTargetBuildFunc(resolved.Node.Target)
	if fn == nil {
		return nil
	}

	pkgName := resolved.Node.PkgName
	spec := s.packages[pkgName]
	pkg := spec.Pkg
	if pkg == nil {
		return fmt.Errorf("package %s is not activated", pkgName)
	}
	prof := s.profileFor(pkgName)
	if bctx := spec.BuildCtx; bctx != nil {
		api.BindBuildContextSyncFlags(bctx, prof.globalFlags)
	}

	var buildDir string
	var recipeDir string
	pkgInfo := spec.Info
	if pkgInfo != nil {
		recipeDir = pkgInfo.RecipeDir
		buildDir = resolveWorkPath(pkgInfo.RecipeDir, pkgInfo.EffectiveBuildDir())
		if buildDir != "" {
			if err := os.MkdirAll(buildDir, 0755); err != nil {
				return fmt.Errorf("create build dir: %s: %w", buildDir, err)
			}
		}
		if err := ensureOutputParentDirs("output parent dir", api.BindTargetVoidOutputs(resolved.Node.Target), pkgInfo.ResolveOutputPath); err != nil {
			return err
		}
	}

	if s.stats != nil {
		s.stats.RecordCallback()
	}
	act := api.BindNewActionContextForTarget(api.BindActionInput{
		BuildCtx:            spec.BuildCtx,
		Package:             pkg,
		Name:                pkgName,
		RecipeDir:           recipeDir,
		SourceDir:           spec.publishSourceDir(),
		BuildDir:            buildDir,
		Toolchain:           prof.toolchain,
		Platform:            spec.Platform,
		GlobalFlags:         prof.globalFlags,
		HostPackage:         spec.Host,
		CompilerIndependent: spec.CompilerIndependent,
		VisibilityHidden:    spec.DefaultVisibilityHidden,
		Context:             s.ctx,
	})
	return api.BindRunTargetCallback(pkg, spec.recipeDir(), act, fn)
}

func sameFileContent(a, b string) bool {
	ha, err := FileHash(a)
	if err != nil {
		return false
	}
	hb, err := FileHash(b)
	if err != nil {
		return false
	}
	return ha == hb
}
