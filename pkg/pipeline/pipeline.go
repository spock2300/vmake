package pipeline

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spock2300/vmake/internal/pkgvis"
	"github.com/spock2300/vmake/internal/scriptcall"
	"github.com/spock2300/vmake/internal/storage"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/kconfig"
	"github.com/spock2300/vmake/pkg/lockfile"
	"github.com/spock2300/vmake/pkg/resolver"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type Paths struct {
	ProjectDir string
	DepsDir    string
	CacheDir   string
	ReposDir   string
	LockPath   string
}

type RuntimeContext struct {
	ws                    *LoadedWorkspace
	Context               context.Context
	Locks                 *storage.Session
	WorkDir               string
	ConfigPath            string
	ConfigDigest          string
	ProfileName           string
	unitName              string
	filterableGlobals     map[string]bool
	Config                *config.ConfigFile
	ResolvedConfig        *config.ResolvedProjectConfig
	DepGraph              *resolver.Graph
	staticFacts           *staticPackageFacts
	applyVisibilityHidden map[string]bool
	applyLinkerScripts    map[string]string
	chipProfile           api.ChipProfile
	PreferredToolchain    string
	peerUnits             map[string]*RuntimeContext
	availUnitNames        []string
	seedDerivedOptions    map[string]map[string]any
	seedDerivedOwners     map[string]map[string]string
	configDepUnits        []string
	crossUnitWrites       []crossUnitDerivedWrite
	derivedOptions        map[string]map[string]any
	derivedOwners         map[string]map[string]string
	Resolver              *resolver.Resolver
	applyGlobalFlags      map[string]api.BindGlobalFlags
	globalMacroDefines    []string
	unitRoots             []string
	activeDeps            map[string][]string
	activeOrder           []string
	activeNeeded          NeededSet
	depsFiltered          bool
	kconfigPlan           *kconfig.Plan
	kconfigPresets        map[string]string
	Lock                  *lockfile.Lock
	LockPath              string
	LockPolicy            resolver.LockPolicy
	Pins                  map[string]string
	SourceLinks           map[string]string

	Paths             *Paths
	TrustChecker      buildscript.ScriptTrustChecker
	ToolchainOverride string
	Toolchains        *toolchain.Manager

	settledConfig *config.EffectiveConfig
	configSettled bool
	evalTiers     []config.ConfigTier
	evalTiersCfg  *config.ConfigFile
}

func (ctx *RuntimeContext) setEvalTiers(tiers []config.ConfigTier) {
	if ctx == nil {
		return
	}
	if len(tiers) == 0 {
		ctx.evalTiers = nil
		ctx.evalTiersCfg = nil
		return
	}
	cloned := make([]config.ConfigTier, len(tiers))
	for i, t := range tiers {
		cloned[i] = config.ConfigTier{Source: t.Source, Config: t.Config.Clone()}
	}
	ctx.evalTiers = cloned
	ctx.evalTiersCfg = ctx.Config
}

func (ctx *RuntimeContext) appendCLIOverrideTier(changes []AppliedChange) {
	if ctx == nil || len(changes) == 0 {
		return
	}
	if ctx.evalTiersCfg != ctx.Config {
		if ctx.Config != nil {
			ctx.setEvalTiers([]config.ConfigTier{{Source: config.ProvenanceUnit, Config: ctx.Config}})
		}
	}
	patch := buildChangesConfigPatch(changes)
	if patch == nil {
		return
	}
	ctx.evalTiers = append(ctx.evalTiers, config.ConfigTier{
		Source: config.ProvenanceOverride,
		Config: patch,
	})
	ctx.evalTiersCfg = ctx.Config
	ctx.invalidateConfigValues()
}

func (ctx *RuntimeContext) overrideConfigPatch() *config.ConfigFile {
	if ctx == nil || len(ctx.evalTiers) == 0 {
		return nil
	}
	var patches []config.ConfigTier
	for _, t := range ctx.evalTiers {
		if t.Source == config.ProvenanceOverride && t.Config != nil {
			patches = append(patches, t)
		}
	}
	if len(patches) == 0 {
		return nil
	}
	out := &config.ConfigFile{
		Version: config.ConfigVersion,
		Entries: make(map[string]*config.EntryConfig),
	}
	for _, t := range patches {
		if t.Config.Global != nil {
			if out.Global == nil {
				out.Global = &config.GlobalConfig{Options: make(map[string]any)}
			}
			if t.Config.Global.Toolchain != "" {
				out.Global.Toolchain = t.Config.Global.Toolchain
			}
			for k, v := range t.Config.Global.Options {
				out.Global.Options[k] = v
			}
		}
		for pkg, entry := range t.Config.Entries {
			if entry == nil {
				continue
			}
			dst := out.Entries[pkg]
			if dst == nil {
				dst = &config.EntryConfig{Options: make(map[string]any)}
				out.Entries[pkg] = dst
			}
			for k, v := range entry.Options {
				dst.Options[k] = v
			}
		}
	}
	return out
}

func buildChangesConfigPatch(changes []AppliedChange) *config.ConfigFile {
	if len(changes) == 0 {
		return nil
	}
	patch := &config.ConfigFile{
		Version: config.ConfigVersion,
		Entries: make(map[string]*config.EntryConfig),
	}
	for _, ch := range changes {
		if ch.Kind != "set" {
			continue
		}
		if ch.Pkg == "" {
			if patch.Global == nil {
				patch.Global = &config.GlobalConfig{Options: make(map[string]any)}
			}
			if ch.Opt == api.ToolchainOptionName {
				if s, ok := ch.Value.(string); ok {
					patch.Global.Toolchain = s
				}
			} else {
				patch.Global.Options[ch.Opt] = ch.Value
			}
			continue
		}
		entry := patch.Entries[ch.Pkg]
		if entry == nil {
			entry = &config.EntryConfig{Options: make(map[string]any)}
			patch.Entries[ch.Pkg] = entry
		}
		entry.Options[ch.Opt] = ch.Value
	}
	return patch
}

// Values returns the evaluated configuration for this context's package set.
// Before the prelude settles the topology it evaluates eagerly; after that it
// answers from one cached evaluation.
func (ctx *RuntimeContext) Values() *config.EffectiveConfig {
	if ctx == nil {
		return evaluateForPackages(nil, nil)
	}
	if ctx.configSettled && ctx.settledConfig != nil {
		return ctx.settledConfig
	}
	ec := evaluateForPackages(ctx, nil)
	if ctx.configSettled {
		ctx.settledConfig = ec
	}
	return ec
}

func (ctx *RuntimeContext) markConfigSettled() {
	if ctx == nil {
		return
	}
	ctx.configSettled = true
	ctx.settledConfig = nil
}

func (ctx *RuntimeContext) invalidateConfigValues() {
	if ctx == nil {
		return
	}
	ctx.settledConfig = nil
}

func (ctx *RuntimeContext) PackageValues(pkg string) (map[string]any, error) {
	return ctx.Values().PackageValues(pkg)
}

// ResolveTopology evaluates the configuration with the dependency filter and
// configure-deps callbacks, which may fail. Values answers from the settled
// result afterwards.
func (ctx *RuntimeContext) ResolveTopology() (*config.EffectiveConfig, error) {
	if ctx == nil {
		return nil, fmt.Errorf("project configuration is not initialized")
	}
	return evalTopologicalConfig(ctx, configRootOverrides(ctx), false)
}

type ResolveParams struct {
	WorkDir           string
	ConfigPath        string
	ConfigDigest      string
	Config            *config.ConfigFile
	ResolvedConfig    *config.ResolvedProjectConfig
	Lock              *lockfile.Lock
	LockPath          string
	IgnoreLock        bool
	LockPolicy        resolver.LockPolicy
	Pins              map[string]string
	SourceLinks       map[string]string
	TrustChecker      buildscript.ScriptTrustChecker
	Paths             *Paths
	ToolchainOverride string
	Toolchains        *toolchain.Manager
}

func NewContext(p ResolveParams) *RuntimeContext {
	ctx := &RuntimeContext{
		WorkDir:           p.WorkDir,
		ConfigPath:        p.ConfigPath,
		ConfigDigest:      p.ConfigDigest,
		ProfileName:       profileNameFromConfigPath(p.ConfigPath),
		Config:            p.Config,
		ResolvedConfig:    p.ResolvedConfig,
		Lock:              p.Lock,
		LockPath:          p.LockPath,
		LockPolicy:        p.LockPolicy,
		Pins:              p.Pins,
		SourceLinks:       p.SourceLinks,
		Paths:             p.Paths,
		TrustChecker:      p.TrustChecker,
		ToolchainOverride: p.ToolchainOverride,
		Toolchains:        p.Toolchains,
	}
	if p.IgnoreLock {
		ctx.LockPolicy.IgnoreAll = true
	}
	if p.ResolvedConfig != nil && !p.ResolvedConfig.MultiUnit && len(p.ResolvedConfig.Units) == 1 {
		ctx.setEvalTiers(p.ResolvedConfig.Units[0].Tiers)
	}
	return ctx
}

func profileNameFromConfigPath(path string) string {
	if path == "" {
		return config.DefaultUnitName
	}
	base := filepath.Base(path)
	base = strings.TrimSuffix(base, filepath.Ext(base))
	if base == "" {
		return config.DefaultUnitName
	}
	return base
}

func (ctx *RuntimeContext) toolchains() *toolchain.Manager {
	if ctx != nil {
		if ctx.Toolchains != nil {
			return ctx.Toolchains
		}
		if ctx.ws != nil && ctx.ws.root != nil && ctx.ws.root.Toolchains != nil {
			return ctx.ws.root.Toolchains
		}
	}
	return toolchain.GetManager()
}

func (ctx *RuntimeContext) effectiveUnitName() string {
	if ctx == nil || ctx.unitName == "" {
		return config.DefaultUnitName
	}
	return ctx.unitName
}

func (ctx *RuntimeContext) effectiveLockPolicy() resolver.LockPolicy {
	if ctx == nil {
		return resolver.LockPolicy{}
	}
	return ctx.LockPolicy
}

func (ctx *RuntimeContext) lockQuery() resolver.LockQuery {
	if ctx == nil {
		return resolver.LockQuery{}
	}
	return resolver.LockQuery{Policy: ctx.effectiveLockPolicy(), Pins: ctx.Pins, Lock: ctx.Lock}
}

func (ctx *RuntimeContext) isLockIgnoredFor(name string) bool {
	return ctx.lockQuery().IgnoredFor(name)
}

func canonicalPkgRef(ctx *RuntimeContext, fromPkg, rawRef string) string {
	if ctx == nil {
		return canonicalPkgRefInGraph(nil, fromPkg, rawRef)
	}
	return canonicalPkgRefInGraph(ctx.DepGraph, fromPkg, rawRef)
}

func canonicalPkgRefInGraph(graph *resolver.Graph, fromPkg, rawRef string) string {
	if rawRef == "" {
		return ""
	}
	container := api.LocalContainerID
	if graph != nil {
		if node := graph.Packages[fromPkg]; node != nil && node.Container != "" {
			container = node.Container
		}
		return graph.CanonicalPackageRef(container, rawRef)
	}
	return api.CanonicalizePackageRef(container, rawRef)
}

func checkPackageVisibility(ctx *RuntimeContext, fromPkg, toPkg string) error {
	if ctx == nil || fromPkg == "" || toPkg == "" || fromPkg == toPkg {
		return nil
	}
	if ctx.Resolver != nil {
		fromVis := ctx.Resolver.VisibilityPath(fromPkg)
		if fromPkg == "@local" {
			fromVis = "@local"
		}
		if err := pkgvis.CheckInternal(fromPkg, fromVis, toPkg, ctx.Resolver.VisibilityPath(toPkg)); err != nil {
			return err
		}
	}
	if ctx.DepGraph != nil {
		if err := ctx.DepGraph.CheckExportVisibility(fromPkg, toPkg); err != nil {
			return err
		}
	}
	return nil
}

func pkgBuildMetaFor(ctx *RuntimeContext, node *resolver.PackageNode, visPath string, unmaterialized bool) build.PkgBuildMeta {
	sourceDeps, _ := activePackageSourceDeps(ctx, node.ID)
	meta := build.PkgBuildMeta{
		Origin:         node.Source.Origin,
		Container:      node.Container,
		Linked:         node.Source.Link != nil,
		Deps:           append([]string(nil), ctx.packageDeps(node.ID)...),
		SourceDeps:     sourceDeps,
		VisPath:        visPath,
		Unmaterialized: unmaterialized,
		Exported:       node.Exported,
		Host:           isHostPackage(ctx, node.ID),
	}
	if ctx != nil && ctx.DepGraph != nil && node.Container != "" {
		if c := ctx.DepGraph.Containers[node.Container]; c != nil && !c.IsLocal() && c.Manifest != nil && c.Manifest.HasExports() {
			meta.ContainerHasExports = true
			meta.InternalRefMap = c.Manifest.InternalRefMap(c.ID)
		}
	}
	return meta
}

func visibleGlobalOptionsFor(ctx *RuntimeContext, node *resolver.PackageNode, pkgOpts, globalOptions map[string]*api.Option) map[string]*api.Option {
	if len(globalOptions) == 0 || (node != nil && isHostPackage(ctx, node.ID)) {
		return nil
	}
	isLocal := node != nil && node.IsLocal()
	visible := make(map[string]*api.Option, len(globalOptions))
	for name, opt := range globalOptions {
		if opt != nil && config.GlobalVisibleToPackage(isLocal, pkgOpts, name, opt) {
			visible[name] = opt
		}
	}
	return visible
}

func visibleGlobalValuesFor(ctx *RuntimeContext, node *resolver.PackageNode, pkgOpts, globalOptions map[string]*api.Option, globalValues map[string]any) map[string]any {
	if len(globalValues) == 0 || (node != nil && isHostPackage(ctx, node.ID)) {
		return nil
	}
	isLocal := node != nil && node.IsLocal()
	visible := make(map[string]any, len(globalValues))
	for name, val := range globalValues {
		opt := globalOptions[name]
		if opt == nil || config.GlobalVisibleToPackage(isLocal, pkgOpts, name, opt) {
			visible[name] = val
		}
	}
	return visible
}

func checkOptionAccess(ctx *RuntimeContext, currentPkg, pkg, name string) error {
	if ctx.DepGraph == nil || ctx.DepGraph.Packages[pkg] == nil {
		return fmt.Errorf("package %q is not in the resolved dependency graph", pkg)
	}
	if err := checkPackageVisibility(ctx, currentPkg, pkg); err != nil {
		return err
	}
	opt := ctx.facts().options[pkg][name]
	if opt != nil && opt.IsInternal() && currentPkg != "" && packageContainerID(ctx, currentPkg) != packageContainerID(ctx, pkg) {
		return fmt.Errorf("option %q in package %q is internal to container %q and cannot be read from %q", name, pkg, packageContainerID(ctx, pkg), currentPkg)
	}
	return nil
}

func newConfigLookup(ctx *RuntimeContext, currentPkg string, base map[string]any, bound func(string) (map[string]any, bool)) func(string, string) (any, *api.Option, error) {
	return newConfigLookupWithEffective(ctx, nil, currentPkg, base, bound)
}

func newConfigLookupWithEffective(ctx *RuntimeContext, ec *config.EffectiveConfig, currentPkg string, base map[string]any, bound func(string) (map[string]any, bool)) func(string, string) (any, *api.Option, error) {
	if base == nil && ctx.Config != nil {
		if ec != nil {
			base = ec.GlobalValues()
		} else {
			base = ProjectGlobalValues(ctx)
		}
	}
	values := make(map[string]map[string]any)
	return func(pkg, name string) (any, *api.Option, error) {
		if ctx.DepGraph == nil {
			return nil, nil, fmt.Errorf("package %q is not in the resolved dependency graph", pkg)
		}
		if currentPkg != "" {
			pkg = canonicalPkgRef(ctx, currentPkg, pkg)
		}
		if err := checkOptionAccess(ctx, currentPkg, pkg, name); err != nil {
			return nil, nil, err
		}
		opts := ctx.facts().options[pkg]
		opt := opts[name]
		if opt == nil {
			if gOpt := ctx.facts().globalOptions[name]; gOpt != nil && gOpt.ExportDefine() {
				opt = gOpt
			}
		}
		if opt == nil {
			opt = implicitPlatformOption(name)
		}
		if opt == nil {
			crossContainer := currentPkg != "" && packageContainerID(ctx, currentPkg) != packageContainerID(ctx, pkg)
			names := make([]string, 0, len(opts)+len(ctx.facts().globalOptions))
			for optionName, candidate := range opts {
				if crossContainer && candidate != nil && candidate.IsInternal() {
					continue
				}
				names = append(names, optionName)
			}
			for optionName, gOpt := range ctx.facts().globalOptions {
				if gOpt != nil && !gOpt.ExportDefine() {
					continue
				}
				if _, exists := opts[optionName]; !exists {
					names = append(names, optionName)
				}
			}
			slices.Sort(names)
			if len(names) == 0 {
				return nil, nil, fmt.Errorf("option %q not found in package %q", name, pkg)
			}
			return nil, nil, fmt.Errorf("option %q not found in package %q (available: %s)", name, pkg, strings.Join(names, ", "))
		}
		if bound != nil {
			if resolved, ok := bound(pkg); ok {
				return resolved[name], opt, nil
			}
		}
		if ctx.Config == nil {
			return base[name], opt, nil
		}
		if resolved, ok := values[pkg]; ok {
			return resolved[name], opt, nil
		}
		var (
			resolved map[string]any
			err      error
		)
		if ec != nil {
			resolved, err = ec.PackageValuesWithBase(pkg, base)
		} else {
			resolved, err = PackageConfigValues(ctx, pkg, base)
		}
		if err != nil {
			return nil, nil, err
		}
		values[pkg] = resolved
		return resolved[name], opt, nil
	}
}

func implicitPlatformOption(name string) *api.Option {
	switch name {
	case api.TargetOSOptionName, api.TargetTripleOptionName:
		return (&api.Option{}).SetType(api.OptionString)
	}
	return nil
}

func PackageConfigValues(ctx *RuntimeContext, name string, globalValues map[string]any) (map[string]any, error) {
	return ctx.Values().PackageValuesWithBase(name, globalValues)
}

func applyBuildContextConfig(buildCtx *api.BuildContext, node *resolver.PackageNode, ctx *RuntimeContext, currentPkg string, allBuildCtxs map[string]*api.BuildContext, emitDefines bool) error {
	var resolvedImports []string
	for _, depName := range buildCtx.ImportConfigs() {
		resolved := canonicalPkgRef(ctx, currentPkg, depName)
		if currentPkg != "" {
			if err := checkPackageVisibility(ctx, currentPkg, resolved); err != nil {
				panic(&api.BuildScriptError{Package: currentPkg, Op: "ImportConfig", Err: err})
			}
		}
		resolvedImports = append(resolvedImports, resolved)
	}
	if len(resolvedImports) > 0 {
		api.BindSetBuildContextImports(buildCtx, resolvedImports)
	}
	if buildCtx.GenConfigDefines() {
		sets := make([]api.BindImportedOptionSet, 0, len(resolvedImports))
		for _, resolved := range resolvedImports {
			var depNode *resolver.PackageNode
			if ctx != nil && ctx.DepGraph != nil {
				depNode = ctx.DepGraph.Packages[resolved]
			}
			depCtx := allBuildCtxs[resolved]
			if depCtx == nil {
				continue
			}
			crossContainer := depNode != nil && node != nil && depNode.Container != node.Container
			depOpts, depVals := api.BindBuildContextConfig(depCtx)
			sets = append(sets, api.BindImportedOptionSet{
				Options:        depOpts,
				Values:         depVals,
				CrossContainer: crossContainer,
			})
		}
		localOpts, localVals := api.BindBuildContextConfig(buildCtx)
		mergedOpts, mergedVals := api.BindMergeImportedOptionSets(
			localOpts,
			localVals,
			sets,
		)
		defines, err := api.BindConfigDefines(mergedOpts, mergedVals)
		if err != nil {
			return fmt.Errorf("package %s: GenerateConfigDefines: %w", currentPkg, err)
		}
		if emitDefines {
			args := make([]any, len(defines))
			for i, d := range defines {
				args[i] = d
			}
			for _, t := range buildCtx.GetTargets() {
				t.AddDefines(args...)
			}
		}
	}
	return nil
}

func DeclareTargets(ctx *RuntimeContext, name string, dirs *api.PkgDirs, tc *toolchain.Toolchain, globalValues map[string]any) (_ *api.BuildContext, err error) {
	return declareTargetsWithSpec(ctx, name, targetDeclarationSpec{
		dirs:         dirs,
		tc:           tc,
		globalValues: globalValues,
	})
}

type targetDeclarationSpec struct {
	dirs         *api.PkgDirs
	tc           *toolchain.Toolchain
	globalValues map[string]any
	knownTargets map[string]map[string]*api.Target
	knownCtxs    map[string]*api.BuildContext
	cross        *targetCrossEnv
}

func declareTargetsWithSpec(ctx *RuntimeContext, name string, spec targetDeclarationSpec) (_ *api.BuildContext, err error) {
	defer scriptcall.Recover(&err)
	if spec.dirs == nil {
		return nil, fmt.Errorf("package %s has no build directories", name)
	}
	var node *resolver.PackageNode
	srcCodeDir := ""
	if ctx != nil && ctx.DepGraph != nil {
		node = ctx.DepGraph.Packages[name]
		if node != nil && (!node.IsLocal() || node.HasOwnGit()) {
			srcCodeDir = packageSourceTree(ctx, name, node)
		}
	}
	buildCtx, err := ActivatePackage(ctx, name, *spec.dirs, spec.tc, spec.globalValues, ActivationOptions{
		SrcCodeDir: srcCodeDir,
		Callbacks: buildPackageCallbacks(packageCallbackInput{
			Ctx:          ctx,
			CurrentPkg:   name,
			GlobalValues: spec.globalValues,
			Mode:         targetRefDeclaration,
			KnownTargets: spec.knownTargets,
			Cross:        spec.cross,
			DepSrcDir: func(pkgName string, depNode *resolver.PackageNode) string {
				if !IsPackageSourcePresent(ctx, pkgName, depNode) {
					return ""
				}
				return ExpectedPackageSourceDir(ctx, pkgName, depNode)
			},
			DepRecipeDir: func(pkgName string, depNode *resolver.PackageNode) string {
				recipeDir := packageRecipeDir(ctx, pkgName, depNode)
				if info, err := os.Stat(recipeDir); err == nil && info.IsDir() {
					return recipeDir
				}
				return ""
			},
		}),
	})
	if err != nil || buildCtx == nil {
		return buildCtx, err
	}
	if err := applyBuildContextConfig(buildCtx, node, ctx, name, spec.knownCtxs, false); err != nil {
		return nil, err
	}
	return buildCtx, nil
}
