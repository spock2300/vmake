package pipeline

import (
	"cmp"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spock2300/vmake/internal/scriptcall"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/repo"
	"github.com/spock2300/vmake/pkg/resolver"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func Require(ctx *RuntimeContext) (err error) {
	defer scriptcall.Recover(&err)
	vlog.Info("Resolving %s...", ctx.WorkDir)

	links, err := ValidateSourceLinks(ctx)
	if err != nil {
		return err
	}
	ctx.SourceLinks = links
	if ctx.Pins == nil && ctx.Paths != nil && ctx.Paths.ProjectDir != "" {
		pins, err := config.LoadProjectPins(ctx.Paths.ProjectDir)
		if err != nil {
			return err
		}
		ctx.Pins = pins
	}

	r := resolver.NewResolver(repo.NewRepoManager(ctx.Paths.ReposDir), ctx.Paths.DepsDir)
	projectRoot := ctx.WorkDir
	if ctx.Paths != nil && ctx.Paths.ProjectDir != "" {
		projectRoot = ctx.Paths.ProjectDir
	}
	r.SetProjectRoot(projectRoot)
	r.SetContext(ctx.Context)
	r.SetSourceManager(repo.NewSourceManager(ctx.Paths.DepsDir, ctx.Paths.CacheDir).WithSession(ctx.Locks).WithContext(ctx.Context))
	r.SetLockfile(ctx.Lock, ctx.effectiveLockPolicy().IgnoreAll)
	r.SetLockPolicy(ctx.effectiveLockPolicy())
	r.SetTrustChecker(ctx.TrustChecker)
	r.SetConfigPins(ctx.Pins)
	r.SetSourceLinks(ctx.SourceLinks)
	committed := false
	defer func() {
		if !committed {
			r.Close()
		}
	}()

	vlog.Info("")
	vlog.Info("Resolving dependencies...")

	resolveStart := time.Now()
	if err := r.ResolveProject(projectRoot, configRootOverrides(ctx)); err != nil {
		return err
	}
	resolveDur := time.Since(resolveStart)

	graph := r.Graph()
	ctx.Resolver, ctx.DepGraph = r, graph
	committed = true

	loads := r.ScriptLoadTimings()
	loadByPkg := make(map[string]struct{ compileMs, mainMs int64 }, len(loads))
	var importMs, digestMs, compileMs, mainMs time.Duration
	for _, ld := range loads {
		importMs += ld.ImportCheck
		digestMs += ld.Digest
		compileMs += ld.Compile
		mainMs += ld.Main
		loadByPkg[ld.Package] = struct{ compileMs, mainMs int64 }{
			compileMs: ld.Compile.Milliseconds(),
			mainMs:    ld.Main.Milliseconds(),
		}
	}
	scriptDur, slowLoads := ctx.Workspace().ensureTimings().recordResolve(resolveDur, loads)

	for _, name := range graph.Order {
		node := graph.Packages[name]
		suffix := ""
		if node.IsLocal() {
			suffix = " (local)"
		}
		if ld, ok := loadByPkg[name]; ok && ld.compileMs+ld.mainMs >= 5 {
			vlog.Verbose("  %s%s [compile %dms, Main %dms]", name, suffix, ld.compileMs, ld.mainMs)
		} else {
			vlog.Verbose("  %s%s", name, suffix)
		}
	}
	emitScriptTimingLine(
		fmt.Sprintf("resolve=%dms (packages=%d, script=%dms: compile=%dms, Main=%dms, digest=%dms, imports=%dms)",
			resolveDur.Milliseconds(), len(loads), scriptDur.Milliseconds(),
			compileMs.Milliseconds(), mainMs.Milliseconds(), digestMs.Milliseconds(), importMs.Milliseconds()),
		scriptDur,
		formatTopCallbacks(slowLoads, true, maxConsoleSlowScriptCallbacks),
	)

	return nil
}

func CollectStaticConfig(ctx *RuntimeContext) (err error) {
	defer scriptcall.Recover(&err)
	if ctx == nil || ctx.Resolver == nil || ctx.DepGraph == nil {
		return nil
	}
	ws := ctx.Workspace()
	if ws.staticCollected {
		return nil
	}
	if err := ctx.Resolver.UpdateOrder(); err != nil {
		return err
	}

	vlog.Info("")
	vlog.Info("Executing OnConfig...")

	if err := collectAllOptionsAndKConfigs(ctx, ws); err != nil {
		return err
	}
	if err := collectChipProfiles(ctx); err != nil {
		return err
	}
	if err := mergeGlobalOptions(ctx); err != nil {
		return err
	}
	extendChipChoice(ctx, nil)
	for _, name := range ctx.DepGraph.Order {
		node := ctx.DepGraph.Packages[name]
		if node == nil || node.Pkg == nil {
			continue
		}
		info := api.BindPackageInfo(node.Pkg)
		if node.SourceOnly {
			if info.HasConditionalSourceRequires {
				allowedOpts := mergedPackageAndGlobalOptions(
					ctx.facts().sourceOnlyOptions[name],
					visibleGlobalOptionsFor(ctx, node, nil, ctx.facts().globalOptions),
				)
				if err := api.BindValidateSourceRequires(node.Pkg, allowedOpts); err != nil {
					return fmt.Errorf("%s: %w", name, err)
				}
			}
			continue
		}
		hasRequires := info.HasRequires || info.HasSourceRequires
		pkgOpts := ctx.facts().options[name]
		rules := ctx.facts().rejectRules[name]
		unitReqs := ctx.facts().unitRequires[name]
		flagRules := ctx.facts().flagRules[name]
		visRules := ctx.facts().visibilityRules[name]
		if !hasRequires && len(pkgOpts) == 0 && len(rules) == 0 && len(unitReqs) == 0 && len(flagRules) == 0 && len(visRules) == 0 {
			continue
		}
		declared := maps.Clone(pkgOpts)
		if declared == nil {
			declared = make(map[string]*api.Option)
		}
		for key, opt := range declared {
			if opt.IsGlobal() {
				declared[key] = ctx.facts().globalOptions[key]
			}
		}
		if hasRequires {
			if err := api.BindValidateRequires(node.Pkg, declared); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
		ruleOpts := mergedPackageAndGlobalOptions(
			declared,
			visibleGlobalOptionsFor(ctx, node, pkgOpts, ctx.facts().globalOptions),
		)
		if err := api.BindValidateConfigConditions(ruleOpts, rules, unitReqs...); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if err := api.BindValidateExtraConfigRules(ruleOpts, flagRules, visRules); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	ws.staticCollected = true
	return nil
}

func ApplyConfigured(ctx *RuntimeContext) (err error) {
	defer scriptcall.Recover(&err)
	if err := CollectStaticConfig(ctx); err != nil {
		return err
	}
	ctx.activeDeps = nil
	ctx.activeOrder = nil
	ctx.activeNeeded = nil
	ctx.depsFiltered = false
	ctx.invalidateConfigValues()
	computeUnitKConfigPresets(ctx)
	if err := validateConfigVisibility(ctx); err != nil {
		return err
	}
	pass := ctx.beginScriptTimingPass("OnConfigureDeps")
	defer pass.discard()
	resolvePreviewDerivedOptions(ctx)
	if err := applyAllConfigCallbacks(ctx); err != nil {
		return err
	}
	pass.emit(ctx.timingUnitLabel(), "", "callbacks", false)
	return setGlobalMacroDefines(ctx, preliminaryGlobalValues(ctx))
}

func computeUnitKConfigPresets(ctx *RuntimeContext) {
	if ctx == nil || len(ctx.facts().kconfigs) == 0 {
		return
	}
	ctx.kconfigPresets = make(map[string]string, len(ctx.facts().kconfigs))
	for name, entries := range ctx.facts().kconfigs {
		if len(entries) == 0 {
			continue
		}
		var configPreset string
		if ctx.Config != nil {
			configPreset = config.GetEntry(ctx.Config, name).SelectedPreset
		}
		if preset := cmp.Or(configPreset, api.BindKConfigSpec(entries[0]).DefaultPreset); preset != "" {
			ctx.kconfigPresets[name] = preset
		}
	}
}

func anyUnitMissingKConfigText(ctx *RuntimeContext, pkgName string) bool {
	if ctx == nil {
		return true
	}
	if ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit {
		for _, u := range ctx.ResolvedConfig.Units {
			if u == nil || u.Config == nil || config.GetEntry(u.Config, pkgName).KConfig == "" {
				return true
			}
		}
		return false
	}
	if ctx.Config == nil {
		return true
	}
	return config.GetEntry(ctx.Config, pkgName).KConfig == ""
}

func collectAllOptionsAndKConfigs(ctx *RuntimeContext, ws *LoadedWorkspace) error {
	pass := ws.beginTimingPass("OnConfig")
	defer pass.discard()

	facts := newStaticPackageFacts()
	ctx.staticFacts = facts
	ws.staticFacts = facts
	ctx.ruleVisibilityHidden = make(map[string]bool)
	ctx.ruleGlobalFlags = make(map[string]api.BindGlobalFlags)
	pkgDirs := packageSourceDirs(ctx)

	for _, name := range ctx.Resolver.GetOrder() {
		node := ctx.DepGraph.Packages[name]
		if node == nil {
			continue
		}
		if node.SourceOnly {
			if node.Pkg != nil && api.BindPackageInfo(node.Pkg).HasConditionalSourceRequires {
				evalStart := time.Now()
				res, err := api.BindEvalConfigIn(node.Pkg, name, pkgDirs[name].RecipeDir, ctx.toolchains())
				ws.ensureTimings().recordPhaseCallback("OnConfig", "", name, time.Since(evalStart))
				if err != nil {
					return err
				}
				if len(res.Options) > 0 {
					localOpts := make(map[string]*api.Option, len(res.Options))
					for k, opt := range res.Options {
						if opt != nil && !opt.IsGlobal() {
							localOpts[k] = opt
						}
					}
					if len(localOpts) > 0 {
						ctx.facts().sourceOnlyOptions[name] = localOpts
					}
				}
			}
			continue
		}

		var opts map[string]*api.Option
		var entries []*api.KConfigEntry
		var pkgDur time.Duration
		evaluated := false
		if node.Pkg != nil {
			evalStart := time.Now()
			res, err := api.BindEvalConfigIn(node.Pkg, name, pkgDirs[name].RecipeDir, ctx.toolchains())
			pkgDur += time.Since(evalStart)
			evaluated = true
			if err != nil {
				ws.ensureTimings().recordPhaseCallback("OnConfig", "", name, pkgDur)
				return err
			}
			ctx.facts().configGlobalFlags[name] = res.Flags
			opts = res.Options
			if len(res.RejectRules) > 0 {
				ctx.facts().rejectRules[name] = res.RejectRules
			}
			if len(res.UnitRequires) > 0 {
				ctx.facts().unitRequires[name] = res.UnitRequires
			}
			if len(res.FlagRules) > 0 {
				ctx.facts().flagRules[name] = res.FlagRules
			}
			if len(res.VisibilityRules) > 0 {
				ctx.facts().visibilityRules[name] = res.VisibilityRules
			}
			entries = res.KConfigs
			if res.DefaultVisibilityHidden {
				ctx.facts().visibilityHidden[name] = true
			}
			if res.HasChipProfile {
				ctx.facts().pkgChipProfiles[name] = res.ChipProfile
			}
			if res.CompilerIndependent {
				ctx.facts().compilerIndependent[name] = true
			}
			if res.HostPackage {
				ctx.facts().hostFlags[name] = true
			}
		}

		if len(opts) > 0 {
			ctx.facts().options[name] = opts
			vlog.Verbose("  %s: %d option(s)", name, len(opts))
		}

		if len(entries) > 0 {
			if isLocalSourceLink(node) {
				if evaluated {
					ws.ensureTimings().recordPhaseCallback("OnConfig", "", name, pkgDur)
				}
				return fmt.Errorf("linked package %s declares KConfig; linked sources do not support KConfig", name)
			}
			sourceDir := pkgDirs[name].RecipeDir
			if node.IsLocal() && node.HasOwnGit() {
				sourceDir = ExpectedPackageSourceDir(ctx, name, node)
			}
			needsSeed := anyUnitMissingKConfigText(ctx, name) && !ws.kconfigSeeded[name]
			for _, e := range entries {
				spec := api.BindKConfigSpec(e)
				if spec.ConfigPath == "" {
					e.SetConfigPath(".config")
				}
				if !filepath.IsAbs(spec.SrcDir) {
					api.BindKConfigSource(e, filepath.Join(sourceDir, spec.SrcDir))
				}
				if needsSeed {
					seedStart := time.Now()
					api.BindKConfigSeedText(e)
					pkgDur += time.Since(seedStart)
				}
			}
			if needsSeed {
				ws.kconfigSeeded[name] = true
			}
			ctx.facts().kconfigs[name] = entries
			vlog.Verbose("  %s: %d kconfig(s)", name, len(entries))
		}

		if evaluated {
			ws.ensureTimings().recordPhaseCallback("OnConfig", "", name, pkgDur)
		}
	}
	pass.emit("", "", "packages", true)
	return nil
}

func applyAllConfigCallbacks(ctx *RuntimeContext) error {
	return applyConfigCallbacksForNeeded(ctx, nil, true)
}

func applyConfigCallbacksForNeeded(ctx *RuntimeContext, needed NeededSet, logHeader bool) error {
	if logHeader {
		vlog.Info("")
		vlog.Info("Applying configuration...")
	}
	ctx.ruleGlobalFlags = make(map[string]api.BindGlobalFlags)
	ctx.ruleVisibilityHidden = make(map[string]bool)
	ctx.invalidateConfigValues()
	applyEC := evaluateForPackages(ctx, needed)
	globalVals := applyEC.ApplyGlobalValues()
	for _, name := range ctx.packageOrder() {
		node := ctx.DepGraph.Packages[name]
		if needed != nil && !needed[name] {
			continue
		}
		if node == nil || node.Pkg == nil {
			continue
		}
		flagRules := ctx.facts().flagRules[name]
		visRules := ctx.facts().visibilityRules[name]
		if len(flagRules) == 0 && len(visRules) == 0 {
			continue
		}

		applyVals, _ := applyEC.PackageValuesWithBase(name, globalVals)
		ruleOpts := mergedPackageAndGlobalOptions(ctx.facts().options[name], applyEC.VisibleGlobalOptions(name))
		if len(flagRules) > 0 {
			flags, err := api.BindEvalGlobalFlagRules(flagRules, applyVals, ruleOpts)
			if err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			ctx.ruleGlobalFlags[name] = flags
		}
		if len(visRules) > 0 {
			hidden, err := api.BindEvalVisibilityRules(visRules, applyVals, ruleOpts)
			if err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			if hidden {
				ctx.ruleVisibilityHidden[name] = true
			}
		}
	}
	return nil
}

var globalMacroExcluded = map[string]bool{
	api.OptimizationOptionName: true,
	api.DebugInfoOptionName:    true,
	api.AssertionsOptionName:   true,
	api.ToolchainOptionName:    true,
	api.TargetOSOptionName:     true,
	api.TargetTripleOptionName: true,
}

func collectGlobalMacroDefines(opts map[string]*api.Option, vals map[string]any) ([]string, error) {
	var defines []string
	definesByName := make(map[string]string)
	owners := make(map[string]string)
	for _, name := range slices.Sorted(maps.Keys(opts)) {
		opt := opts[name]
		if !opt.ExportDefine() {
			continue
		}
		if globalMacroExcluded[name] && opt.MacroName() == "" {
			continue
		}
		val, ok := vals[name]
		if !ok || val == nil {
			val = opt.Default()
		}
		if val == nil {
			continue
		}
		val = api.NormalizeOptionValue(opt, val)
		optionDefines, err := api.BindOptionMacroDefines(opt, val)
		if err != nil {
			if valueErr := validateDeclaredOptionValue(opt, val); valueErr != nil {
				return nil, fmt.Errorf("global.options.%s: %w", name, valueErr)
			}
			return nil, fmt.Errorf("global.options.%s: invalid C macro name; check SetMacroName and the option value", name)
		}
		for _, define := range optionDefines {
			macro, _, _ := strings.Cut(define, "=")
			if prev, exists := definesByName[macro]; exists {
				if prev != define {
					return nil, fmt.Errorf("macro conflict between global.options.%s and global.options.%s; use distinct macro names", owners[macro], name)
				}
				continue
			}
			definesByName[macro] = define
			owners[macro] = name
			defines = append(defines, define)
		}
	}
	slices.Sort(defines)
	return defines, nil
}

func mergeGlobalOptions(ctx *RuntimeContext) error {
	return mergeGlobalOptionsFiltered(ctx, nil)
}

func mergeGlobalOptionsFiltered(ctx *RuntimeContext, needed NeededSet) error {
	mgr := ctx.toolchains()
	var tcList []string
	if tcs, err := mgr.ListToolchains(); err == nil {
		tcList = slices.Sorted(maps.Keys(tcs))
	}

	allDefs := ctx.facts().options
	if needed != nil {
		allDefs = make(map[string]map[string]*api.Option, len(needed))
		for pkgName, opts := range ctx.facts().options {
			if needed[pkgName] {
				allDefs[pkgName] = opts
			}
		}
	}

	var err error
	facts := ctx.detachFacts()
	facts.globalOptions, err = api.MergeGlobalOptions(allDefs, tcList)
	if err != nil {
		return fmt.Errorf("global options error: %w", err)
	}
	if needed != nil && ctx.Config != nil && ctx.Config.Global != nil {
		for key := range ctx.Config.Global.Options {
			if ctx.filterableGlobals[key] && facts.globalOptions[key] == nil {
				delete(ctx.Config.Global.Options, key)
				if ctx.evalTiersCfg == ctx.Config {
					for i := range ctx.evalTiers {
						if tCfg := ctx.evalTiers[i].Config; tCfg != nil && tCfg.Global != nil {
							delete(tCfg.Global.Options, key)
						}
					}
				}
			}
		}
	}
	ctx.invalidateConfigValues()
	return nil
}

func updateGlobalMacroDefines(ctx *RuntimeContext) error {
	return setGlobalMacroDefines(ctx, ctx.Values().BuildGlobalValues())
}

func setGlobalMacroDefines(ctx *RuntimeContext, values map[string]any) error {
	defines, err := collectGlobalMacroDefines(ctx.facts().globalOptions, values)
	if err != nil {
		return fmt.Errorf("global option macro export: %w", err)
	}
	ctx.globalMacroDefines = defines
	return nil
}

func resolveWithDefault(flagVal, configVal, defaultVal string) string {
	return cmp.Or(flagVal, configVal, defaultVal)
}

func ResolveToolchainName(cfg *config.ConfigFile, flagValue, fallback string) string {
	return ResolveToolchainNameFor(nil, cfg, flagValue, fallback)
}

func ResolveToolchainNameFor(mgr *toolchain.Manager, cfg *config.ConfigFile, flagValue, fallback string) string {
	var configTC string
	if cfg != nil && cfg.Global != nil {
		configTC = cfg.Global.Toolchain
	}
	if fallback == "" {
		if mgr == nil {
			mgr = toolchain.GetManager()
		}
		fallback = mgr.GetDefaultToolchain()
	}
	return resolveWithDefault(flagValue, configTC, fallback)
}

func packageVisibilityHidden(ctx *RuntimeContext, pkgName string) bool {
	if ctx == nil {
		return false
	}
	if len(ctx.facts().visibilityRules[pkgName]) > 0 && ctx.ruleVisibilityHidden != nil {
		return ctx.ruleVisibilityHidden[pkgName]
	}
	return ctx.facts().visibilityHidden[pkgName]
}

func packageChipProfileFor(ctx *RuntimeContext, pkgName string, _ *resolver.PackageNode) (api.ChipProfile, bool) {
	if ctx != nil && ctx.facts().pkgChipProfiles != nil {
		if p, ok := ctx.facts().pkgChipProfiles[pkgName]; ok && p.Name != "" {
			return p, true
		}
	}
	return api.ChipProfile{}, false
}

func isCompilerIndependent(ctx *RuntimeContext, name string) bool {
	return ctx != nil && ctx.ws != nil && ctx.facts().compilerIndependent[name]
}

func isHostPackage(ctx *RuntimeContext, pkgName string) bool {
	if ctx != nil && ctx.facts().hostFlags != nil {
		return ctx.facts().hostFlags[pkgName]
	}
	return false
}
