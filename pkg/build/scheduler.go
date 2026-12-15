package build

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"time"

	"github.com/spock2300/vmake/internal/buildruntime"
	"github.com/spock2300/vmake/pkg/api"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/toolchain"
)

const (
	subdirObjects   = "object"
	subdirGenerated = "generated"
)

type ResolvedTarget struct {
	Node                        *BuildNode
	SourceFiles                 []string
	AllIncludes                 []string
	AllDefines                  []string
	AllCFlags                   []string
	AllCxxFlags                 []string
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
	src     string
	objPath string
	deps    []string
	changed bool
	err     error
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
	return resolvePkgPath(pi.SourceDir, pi.EffectiveBuildDir(), path)
}

func (pi *PkgInfo) OutputPath(subpath string) string {
	if pi.BuildDir != "" {
		return filepath.Join(pi.BuildDir, subpath)
	}
	return BuildPath(".", pi.BuildKey, subpath)
}

func (pi *PkgInfo) GeneratedDir() string {
	if pi.BuildDir != "" {
		return filepath.Join(pi.BuildDir, subdirGenerated)
	}
	return BuildPath(".", pi.BuildKey, subdirGenerated)
}

func (pi *PkgInfo) RspDir() string {
	return pi.OutputPath(filepath.Join("state", "rsp"))
}

type toolProfile struct {
	voidIdentityMu sync.Mutex
	voidIdentity   string
	toolchain      *toolchain.Toolchain
	platform       api.Platform
	resolvedTools  *ResolvedTools
	compiler       *Compiler
	linker         *Linker
	axes           api.BuildAxes
	globalFlags    [4][]string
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

type packageGeneration struct {
	done chan struct{}
	err  error
}

type Scheduler struct {
	ctx            context.Context
	graph          *BuildGraph
	closure        TargetClosure
	defaultProfile *toolProfile
	pkgProfiles    map[string]*toolProfile
	packages       map[string]PackageSpec
	ccWriter       *CompileCommandsWriter
	pkgGenerated   map[string]bool
	rootDir        string
	includeTests   bool
	numWorkers     int
	keepGoing      bool
	explain        bool
	hashes         *fileHashCache
	stats          *BuildStats
	session        *Session
	canonCache     *pathCanonCache

	auditor         *headerAuditor
	auditorMu       sync.Mutex
	genMu           sync.Mutex
	genRuleMu       sync.Mutex
	publishMu       sync.Mutex
	genErr          map[string]error
	generation      map[string]*packageGeneration
	genOutputs      map[string]string
	publishLocks    map[string]*sync.Mutex
	fallbackProfile toolProfile
	gate            *buildruntime.Gate
	gateOnce        sync.Once
}

func (s *Scheduler) publishLock(pkgName string) *sync.Mutex {
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	if s.publishLocks == nil {
		s.publishLocks = make(map[string]*sync.Mutex)
	}
	lock := s.publishLocks[pkgName]
	if lock == nil {
		lock = &sync.Mutex{}
		s.publishLocks[pkgName] = lock
	}
	return lock
}

func (s *Scheduler) executionGate() *buildruntime.Gate {
	s.gateOnce.Do(func() {
		if s.gate != nil {
			return
		}
		capacity := s.numWorkers
		if capacity < 1 {
			capacity = runtime.NumCPU()
		}
		if capacity < 1 {
			capacity = 1
		}
		s.gate = buildruntime.NewGate(capacity)
	})
	return s.gate
}

func (s *Scheduler) acquireExecutionSlot(ctx context.Context) (func(), error) {
	return s.executionGate().Reserve(ctx, 1)
}

func (s *Scheduler) profileFor(pkgName string) *toolProfile {
	if p := s.pkgProfiles[pkgName]; p != nil {
		return p
	}
	if s.defaultProfile != nil {
		return s.defaultProfile
	}
	return &s.fallbackProfile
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
	placement := resolved.Placement
	outcome.Placement = placement
	if target.Kind() == api.TargetVoid {
		outcome.Result.Outputs = unique(append(append([]string{}, placement.VoidOutputs...), placement.PostLinkOutputs...))
	} else {
		outcome.Result.Outputs = append([]string{}, placement.PostLinkOutputs...)
		if target.Kind() != api.TargetObject {
			outcome.Result.Outputs = append([]string{resolveWorkPath(pkgInfo.SourceDir, placement.OutputPath)}, outcome.Result.Outputs...)
		}
	}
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
	closure := s.activeClosure()
	s.closure = closure
	errs := s.runClosure(closure)
	root := s.rootDir
	if root == "" {
		root = "."
	}
	if err := s.ccWriter.Save(filepath.Join(root, "build", "compile_commands.json")); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

type targetRunResult struct {
	name string
	err  error
}

func (s *Scheduler) runClosure(closure TargetClosure) []error {
	orderIndex := make(map[string]int, len(closure.Order))
	for i, name := range closure.Order {
		orderIndex[name] = i
	}
	indegree := make(map[string]int, len(closure.Order))
	dependents := make(map[string][]string, len(closure.Order))
	failedDeps := make(map[string]int, len(closure.Order))
	for _, name := range closure.Order {
		indegree[name] = 0
	}
	for _, name := range closure.Order {
		node := s.graph.Nodes[name]
		if node == nil {
			continue
		}
		seen := make(map[string]bool)
		for _, dep := range node.Deps {
			if !closure.Active[dep] || seen[dep] {
				continue
			}
			seen[dep] = true
			indegree[name]++
			dependents[dep] = append(dependents[dep], name)
		}
	}
	sortByName := func(names []string) {
		sort.SliceStable(names, func(i, j int) bool { return orderIndex[names[i]] < orderIndex[names[j]] })
	}
	var ready []string
	for _, name := range closure.Order {
		if indegree[name] == 0 {
			ready = append(ready, name)
		}
	}
	sortByName(ready)
	workers := s.numWorkers
	if workers <= 0 {
		workers = runtime.NumCPU()
		if workers < 1 {
			workers = 1
		}
	}
	completed := make(chan targetRunResult, len(closure.Order))
	inFlight := 0
	remaining := len(closure.Order)
	stop := false
	failures := make(map[string]error)
	var ctxErr error
	type doneNode struct {
		name   string
		failed bool
	}
	markDone := func(name string, failed bool) {
		queue := []doneNode{{name: name, failed: failed}}
		for len(queue) > 0 {
			current := queue[0]
			queue = queue[1:]
			remaining--
			for _, dep := range dependents[current.name] {
				indegree[dep]--
				if current.failed {
					failedDeps[dep]++
				}
				if indegree[dep] != 0 {
					continue
				}
				if failedDeps[dep] > 0 {
					vlog.Info("[skip] %s (dependency failed)", dep)
					queue = append(queue, doneNode{name: dep, failed: true})
				} else {
					ready = append(ready, dep)
				}
			}
		}
	}
	runTarget := func(name string) error {
		node := s.graph.Nodes[name]
		buildKey := ""
		if node != nil {
			if info := s.pkgInfo(node.PkgName); info != nil {
				buildKey = info.BuildKey
			}
		}
		if s.session != nil {
			return s.session.ExecuteKeyed(buildKey, name, func() error { return s.Build(name) })
		}
		return s.Build(name)
	}
	gate := s.executionGate()
	for remaining > 0 {
		var batch []string
		for !stop && inFlight+len(batch) < workers && len(ready) > 0 {
			if err := s.ctx.Err(); err != nil {
				ctxErr = err
				stop = true
				break
			}
			sortByName(ready)
			batch = append(batch, ready[0])
			ready = ready[1:]
		}
		if len(batch) > 0 && !stop {
			gate.AddActive(len(batch))
			inFlight += len(batch)
			for _, name := range batch {
				go func(name string) {
					completed <- targetRunResult{name: name, err: runTarget(name)}
				}(name)
			}
		}
		if inFlight == 0 {
			if stop || (len(ready) == 0 && remaining > 0) {
				break
			}
			continue
		}
		res := <-completed
		inFlight--
		gate.AddActive(-1)
		if res.err != nil {
			failures[res.name] = res.err
			if !s.keepGoing || s.ctx.Err() != nil {
				stop = true
			}
		}
		markDone(res.name, res.err != nil)
	}
	var errs []error
	for _, name := range closure.Order {
		if err, ok := failures[name]; ok {
			errs = append(errs, err)
		}
	}
	if ctxErr != nil {
		duplicate := false
		for _, err := range errs {
			if errors.Is(err, ctxErr) {
				duplicate = true
				break
			}
		}
		if !duplicate {
			errs = append(errs, ctxErr)
		}
	}
	return errs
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

	pkgInfo, err := s.pkgInfoOf(node.PkgName)
	if err != nil {
		return nil, wrapTargetError(fullName, "prepare", err)
	}
	workDir := pkgInfo.SourceDir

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
		objs, compiled, err = s.compileAll(resolved, pkgInfo)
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
	s.genMu.Lock()
	if s.pkgGenerated[pkgName] {
		err := s.genErr[pkgName]
		s.genMu.Unlock()
		return err
	}
	if s.generation == nil {
		s.generation = make(map[string]*packageGeneration)
	}
	if entry := s.generation[pkgName]; entry != nil {
		s.genMu.Unlock()
		<-entry.done
		return entry.err
	}
	entry := &packageGeneration{done: make(chan struct{})}
	s.generation[pkgName] = entry
	s.genMu.Unlock()

	err := s.preparePackageGenerated(pkgName)

	s.genMu.Lock()
	entry.err = err
	if s.pkgGenerated == nil {
		s.pkgGenerated = make(map[string]bool)
	}
	if s.genErr == nil {
		s.genErr = make(map[string]error)
	}
	s.pkgGenerated[pkgName] = true
	s.genErr[pkgName] = err
	close(entry.done)
	s.genMu.Unlock()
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
	buildDir := resolveWorkPath(pkgInfo.SourceDir, pkgInfo.EffectiveBuildDir())
	if bctx.GenConfigHeader() {
		generatedDir := resolveWorkPath(pkgInfo.SourceDir, pkgInfo.GeneratedDir())
		if err := s.generateConfigHeader(pkgName, bctx, generatedDir); err != nil {
			return err
		}
	}
	if !api.BindBuildContextHasGenerators(bctx) {
		return nil
	}
	return api.BindBuildContextRunGenerators(bctx, pkgInfo.SourceDir, buildDir, func(outPath string) {
		if s.hashes != nil {
			s.hashes.evict(pkgInfo.SourceDir, []string{outPath})
		}
	})
}

func (s *Scheduler) prepareTarget(resolved *ResolvedTarget, pkgInfo *PkgInfo, workDir string) error {
	node := resolved.Node

	genRules := node.Target.GenRules()
	if len(genRules) > 0 {
		generatedDir := resolveWorkPath(workDir, pkgInfo.GeneratedDir())
		if err := s.runTargetGenRules(resolved, genRules, generatedDir, workDir); err != nil {
			return err
		}
	}

	if err := os.MkdirAll(resolveWorkPath(workDir, pkgInfo.OutputPath(subdirObjects)), 0755); err != nil {
		return fmt.Errorf("create build directory: %w", err)
	}
	return nil
}

func (s *Scheduler) runTargetGenRules(resolved *ResolvedTarget, rules []api.GenRule, generatedDir, workDir string) error {
	s.genRuleMu.Lock()
	defer s.genRuleMu.Unlock()
	if s.genOutputs == nil {
		s.genOutputs = make(map[string]string)
	}
	type claim struct {
		path  string
		owner string
		fresh bool
	}
	claims := make([]claim, 0, len(rules))
	for _, rule := range rules {
		output := filepath.Join(generatedDir, rule.OutputStem()+".h")
		owner := resolved.Node.FullName + ":" + rule.Input()
		if prev, ok := s.genOutputs[output]; ok {
			if prev != owner {
				return fmt.Errorf("duplicate gen rule output %s from %s and %s", output, prev, owner)
			}
			continue
		}
		s.genOutputs[output] = owner
		claims = append(claims, claim{path: output, owner: owner, fresh: true})
	}
	err := runGenRulesContext(s.ctx, rules, generatedDir, workDir)
	if err != nil {
		for _, c := range claims {
			if c.fresh && s.genOutputs[c.path] == c.owner {
				delete(s.genOutputs, c.path)
			}
		}
	}
	return err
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
