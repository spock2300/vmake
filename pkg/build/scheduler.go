package build

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/spock2300/vmake/pkg/api"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/toolchain"
)

const (
	subdirObjects   = "obj"
	subdirGenerated = "generated"
)

type ResolvedTarget struct {
	Node                        *BuildNode
	SourceFiles                 []string
	AllIncludes                 []string
	AllDefines                  []string
	AllCFlags                   []string
	AllCxxFlags                 []string
	PrefixMaps                  []string
	AllLdFlags                  []string
	AllLinks                    []string
	DepArtifacts                []string
	ObjectInputs                []string
	OutputPath                  string
	VersionScript               string
	LinkerScript                string
	ExcludeLibs                 []string
	SymbolBinding               string
	AllowedPublicIncludes       []allowedInclude
	DirectAllowedPublicIncludes []allowedInclude
	DeclaredDepPkgs             map[string]bool
	DirectDepPkgs               map[string]bool
	Placement                   ArtifactPlacement
}

type compileResult struct {
	objPath string
	changed bool
}

type PkgInfo struct {
	api.PkgDirs
	BuildKey string
}

func (pi *PkgInfo) EffectiveBuildDir() string {
	if pi.BuildDir != "" {
		return pi.BuildDir
	}
	return BuildPath(".", pi.BuildKey, "")
}

func (pi *PkgInfo) ResolvePath(path string) string {
	if pi == nil {
		return path
	}
	return resolvePkgPath(pi.RecipeDir, pi.EffectiveBuildDir(), path)
}

func (pi *PkgInfo) ResolveOutputPath(path string) string {
	if pi == nil {
		return path
	}
	return resolveOutputPath(pi.RecipeDir, pi.EffectiveBuildDir(), path)
}

func (pi *PkgInfo) OutputPath(subpath string) string {
	return filepath.Join(pi.EffectiveBuildDir(), subpath)
}

func (pi *PkgInfo) GeneratedDir() string {
	return pi.OutputPath(subdirGenerated)
}

func (pi *PkgInfo) RspDir() string {
	return pi.OutputPath(filepath.Join("state", "rsp"))
}

type toolProfile struct {
	voidIdentity  string
	toolchain     *toolchain.Toolchain
	platform      api.Platform
	resolvedTools *ResolvedTools
	compiler      *Compiler
	linker        *Linker
	axes          api.BuildAxes
	globalFlags   [4][]string
}

func newToolProfile(
	ctx context.Context,
	tc *toolchain.Toolchain,
	platform api.Platform,
	axes api.BuildAxes,
	globalFlags [4][]string,
	tools *ResolvedTools,
) *toolProfile {
	if axes == (api.BuildAxes{}) {
		axes = api.ResolveBuildAxes(nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	platform.OS = platform.OSOrHost()
	var compiler *Compiler
	var linker *Linker
	if tools != nil {
		compiler = NewCompiler(tools)
		linker = NewLinker(tools)
		linker.run = gnuRunnerContext(ctx, tools.env)
	}
	var flags [4][]string
	for i := range flags {
		flags[i] = append([]string(nil), globalFlags[i]...)
	}
	return &toolProfile{
		toolchain:     tc,
		platform:      platform,
		resolvedTools: tools,
		compiler:      compiler,
		linker:        linker,
		axes:          axes,
		globalFlags:   flags,
	}
}

func (p *toolProfile) toolIdentity() string {
	if p == nil || p.resolvedTools == nil {
		return ""
	}
	return p.resolvedTools.CCKey()
}

func (p *toolProfile) commandEnv() map[string]string {
	if p == nil {
		return nil
	}
	if p.resolvedTools != nil {
		return p.resolvedTools.env
	}
	if p.toolchain != nil {
		return p.toolchain.CommandEnv()
	}
	return nil
}

func (p *toolProfile) toolchainEnv() map[string]string {
	if p == nil || p.toolchain == nil {
		return nil
	}
	return p.toolchain.CommandEnv()
}

type Scheduler struct {
	ctx            context.Context
	graph          *BuildGraph
	closure        TargetClosure
	blockedTargets map[string]bool
	defaultProfile *toolProfile
	pkgProfiles    map[string]*toolProfile
	packages       map[string]PackageSpec
	ccWriter       *CompileCommandsWriter
	pkgGenerated   map[string]bool
	genErr         map[string]error
	genOutputs     map[string]api.GenRule
	rootDir        string
	includeTests   bool
	numWorkers     int
	keepGoing      bool
	explain        bool
	hashes         *fileHashCache
	stats          *BuildStats
	session        *Session
	canonCache     *pathCanonCache

	auditor   *headerAuditor
	auditorMu sync.Mutex
}

func (s *Scheduler) profileFor(pkgName string) *toolProfile {
	if p := s.pkgProfiles[pkgName]; p != nil {
		return p
	}
	if s.defaultProfile == nil {
		s.defaultProfile = &toolProfile{}
	}
	return s.defaultProfile
}

func (s *Scheduler) targetOutcomeFor(node *BuildNode, pkgInfo *PkgInfo, resolved *ResolvedTarget, actionRan bool) *targetOutcome {
	target := node.Target
	status := TargetStatusUpToDate
	if actionRan {
		status = TargetStatusBuilt
	}
	outcome := &targetOutcome{
		FullName: node.FullName,
		Result: TargetResult{
			Package: node.PkgName,
			Target:  target.Name(),
			Kind:    string(target.Kind()),
			Status:  status,
		},
	}
	outcome.Placement = resolved.Placement
	outcome.Result.Outputs = resolved.Placement.outputFiles(pkgInfo.RecipeDir)
	return outcome
}

func (s *Scheduler) auditorFor() *headerAuditor {
	s.auditorMu.Lock()
	defer s.auditorMu.Unlock()
	env := headerAuditEnv{
		Graph:      s.graph,
		Packages:   s.packages,
		RootDir:    s.rootDir,
		canonCache: s.canonCache,
	}
	if s.auditor == nil || s.auditor.env.Graph != env.Graph || s.auditor.env.RootDir != env.RootDir {
		s.auditor = newHeaderAuditor(env)
	}
	return s.auditor
}

func (s *Scheduler) Stats() *BuildStats {
	return s.stats
}

func (s *Scheduler) GetPkgInfo(pkgName string) (*PkgInfo, bool) {
	spec, ok := s.packages[pkgName]
	if !ok || spec.Info == nil {
		return nil, false
	}
	return spec.Info, true
}

func (s *Scheduler) pkgInfo(pkgName string) *PkgInfo {
	return s.packages[pkgName].Info
}

func (s *Scheduler) pkgInfoOf(pkgName string) (*PkgInfo, error) {
	info := s.pkgInfo(pkgName)
	if info == nil {
		return nil, fmt.Errorf("package %s has no build dirs registered", pkgName)
	}
	return info, nil
}

func (s *Scheduler) activeClosure() TargetClosure {
	if s.closure.Active != nil {
		return s.closure
	}
	return s.graph.ActiveClosure(ClosureOptions{IncludeTests: s.includeTests})
}

func (s *Scheduler) BuildAll() error {
	var errs []error
	failedTargets := make(map[string]bool)
	closure := s.activeClosure()
	s.closure = closure
	err := closure.ForEach(s.graph, func(node *BuildNode) error {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		if s.blockedTargets[node.FullName] || s.depsFailed(node, failedTargets) {
			vlog.Info("[skip] %s (dependency failed)", node.FullName)
			failedTargets[node.FullName] = true
			return nil
		}
		var buildErr error
		if s.session != nil {
			buildKey := ""
			if info := s.pkgInfo(node.PkgName); info != nil {
				buildKey = info.BuildKey
			}
			buildErr = s.session.ExecuteKeyed(buildKey, node.FullName, func() error {
				return s.Build(node.FullName)
			})
		} else {
			buildErr = s.Build(node.FullName)
		}
		if buildErr != nil {
			failedTargets[node.FullName] = true
			errs = append(errs, buildErr)
			if !s.keepGoing || s.ctx.Err() != nil {
				return buildErr
			}
		}
		return nil
	})
	if err != nil && !errors.Is(errors.Join(errs...), err) {
		errs = append(errs, err)
	}
	if s.rootDir != "" {
		if err := s.ccWriter.Save(filepath.Join(s.rootDir, "build", "compile_commands.json")); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Scheduler) depsFailed(node *BuildNode, failedTargets map[string]bool) bool {
	for _, dep := range node.Deps {
		if failedTargets[dep] {
			return true
		}
	}
	return false
}

func (s *Scheduler) Build(fullName string) error {
	start := time.Now()
	outcome, err := s.buildTargetOutcome(fullName)
	if err != nil || outcome == nil {
		return err
	}
	outcome.Result.DurationMs = time.Since(start).Milliseconds()
	if s.stats != nil {
		outcome.Result.Size = s.stats.TargetSize(fullName)
	}
	if s.session != nil {
		if info := s.pkgInfo(s.graph.Nodes[fullName].PkgName); info != nil {
			outcome.BuildKey = info.BuildKey
		}
		s.session.recordTarget(*outcome)
	}
	return nil
}

func (s *Scheduler) buildTargetOutcome(fullName string) (*targetOutcome, error) {
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}
	node, err := s.graph.GetNode(fullName)
	if err != nil {
		return nil, err
	}

	if !s.activeClosure().Has(fullName) {
		return nil, nil
	}

	if reason := api.BindTargetSkipReason(node.Target); reason != "" {
		vlog.Verbose("[skip] %s (%s)", fullName, reason)
		return &targetOutcome{
			FullName: node.FullName,
			Result: TargetResult{
				Package:    node.PkgName,
				Target:     node.Target.Name(),
				Kind:       string(node.Target.Kind()),
				Outputs:    []string{},
				Status:     TargetStatusSkipped,
				SkipReason: reason,
			},
		}, nil
	}

	pkgInfo, err := s.pkgInfoOf(node.PkgName)
	if err != nil {
		return nil, wrapTargetError(fullName, "prepare", err)
	}
	workDir := pkgInfo.RecipeDir

	vlog.Verbose("[%s]", fullName)

	if err := s.ensurePackageGenerated(node.PkgName); err != nil {
		return nil, wrapTargetError(fullName, "prepare", err)
	}

	resolved, err := s.resolveTarget(node)
	if err != nil {
		return nil, wrapTargetError(fullName, "prepare", err)
	}

	if err := s.prepareTarget(resolved, pkgInfo, workDir); err != nil {
		return nil, wrapTargetError(fullName, "prepare", err)
	}

	stage := "link"
	if node.Target.Kind() == api.TargetVoid {
		stage = "build"
	}
	actionRan := false
	numFiles := len(resolved.SourceFiles)
	if numFiles == 0 || node.Target.Prebuilt() != "" {
		actionRan, err = s.finalizeTarget(resolved, pkgInfo, nil)
	} else {
		var objs []string
		var compiled bool
		objs, compiled, err = s.compileAll(resolved)
		if err != nil {
			return nil, wrapTargetError(fullName, "compile", err)
		}
		var linked bool
		linked, err = s.finalizeTarget(resolved, pkgInfo, objs)
		actionRan = compiled || linked
	}
	if err != nil {
		return nil, wrapTargetError(fullName, stage, err)
	}
	return s.targetOutcomeFor(node, pkgInfo, resolved, actionRan), nil
}

func (s *Scheduler) ensurePackageGenerated(pkgName string) error {
	if s.pkgGenerated[pkgName] {
		return s.genErr[pkgName]
	}
	err := s.preparePackageGenerated(pkgName)
	if s.pkgGenerated == nil {
		s.pkgGenerated = make(map[string]bool)
	}
	if s.genErr == nil {
		s.genErr = make(map[string]error)
	}
	s.pkgGenerated[pkgName] = true
	s.genErr[pkgName] = err
	return err
}

func (s *Scheduler) preparePackageGenerated(pkgName string) error {
	spec := s.packages[pkgName]
	bctx := spec.BuildCtx
	if bctx == nil {
		return nil
	}
	pkgInfo := spec.Info
	if pkgInfo == nil {
		return nil
	}
	buildDir := resolveWorkPath(pkgInfo.RecipeDir, pkgInfo.EffectiveBuildDir())
	if api.BindBuildContextGenConfigHeader(bctx) {
		generatedDir := resolveWorkPath(pkgInfo.RecipeDir, pkgInfo.GeneratedDir())
		if err := s.generateConfigHeader(pkgName, bctx, generatedDir); err != nil {
			return err
		}
	}
	if !api.BindBuildContextHasGenerators(bctx) {
		return nil
	}
	if err := os.MkdirAll(buildDir, 0755); err != nil {
		return fmt.Errorf("create generator build directory: %w", err)
	}
	return api.BindBuildContextRunGenerators(bctx, spec.recipeDir(), buildDir, func(outPath string) {
		if s.hashes != nil {
			s.hashes.evict(pkgInfo.RecipeDir, []string{outPath})
		}
	})
}

func (s *Scheduler) prepareTarget(resolved *ResolvedTarget, pkgInfo *PkgInfo, workDir string) error {
	node := resolved.Node

	genRules := api.BindTargetGenRules(node.Target)
	if len(genRules) > 0 {
		generatedDir := resolveWorkPath(workDir, pkgInfo.GeneratedDir())
		if err := s.runTargetGenRules(genRules, generatedDir, workDir); err != nil {
			return err
		}
	}

	if err := os.MkdirAll(resolveWorkPath(workDir, pkgInfo.OutputPath(subdirObjects)), 0755); err != nil {
		return fmt.Errorf("create build directory: %w", err)
	}
	return nil
}

func (s *Scheduler) runTargetGenRules(rules []api.GenRule, generatedDir, workDir string) error {
	if s.genOutputs == nil {
		s.genOutputs = make(map[string]api.GenRule)
	}
	var pending []api.GenRule
	for _, rule := range rules {
		output := filepath.Join(generatedDir, rule.OutputStem()+".h")
		if prev, ok := s.genOutputs[output]; ok {
			if prev != rule {
				return fmt.Errorf("duplicate gen rule output %s from %s and %s", output, prev.Input(), rule.Input())
			}
			continue
		}
		pending = append(pending, rule)
	}
	if err := runGenRulesContext(s.ctx, pending, generatedDir, workDir); err != nil {
		return err
	}
	for _, rule := range pending {
		s.genOutputs[filepath.Join(generatedDir, rule.OutputStem()+".h")] = rule
	}
	return nil
}

func unique(s []string) []string {
	if len(s) == 0 {
		return s
	}
	seen := make(map[string]bool, len(s))
	result := make([]string, 0, len(s))
	for _, v := range s {
		if !seen[v] {
			seen[v] = true
			result = append(result, v)
		}
	}
	return result
}
