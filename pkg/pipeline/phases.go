package pipeline

import (
	"fmt"
	"maps"
	"path/filepath"
	"sort"
	"strings"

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

	if err := r.ResolveProject(projectRoot, configRootOverrides(ctx)); err != nil {
		return err
	}

	graph := r.Graph()
	ctx.Resolver, ctx.DepGraph = r, graph
	committed = true

	for _, name := range graph.Order {
		node := graph.Packages[name]
		if node.IsLocal() {
			vlog.Verbose("  %s (local)", name)
		} else {
			vlog.Verbose("  %s", name)
		}
	}

	return nil
}

func CollectStaticConfig(ctx *RuntimeContext) (err error) {
	defer scriptcall.Recover(&err)
	if ctx == nil || ctx.Resolver == nil || ctx.DepGraph == nil {
		return nil
	}
	ws := ctx.Workspace()
	if ws.staticCollected {
		bindWorkspaceStaticFields(ctx, ws)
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
		if node.Pkg == nil || !api.BindPackageInfo(node.Pkg).HasRequires {
			continue
		}
		declared := maps.Clone(ctx.allOptions[name])
		for key, opt := range declared {
			if opt.IsGlobal() {
				declared[key] = ctx.globalOptions[key]
			}
		}
		if err := api.BindValidateRequires(node.Pkg, declared); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	ws.PkgOptions = ctx.allOptions
	ws.PkgKConfigs = ctx.allKConfigs
	ws.PkgChipProfiles = ctx.pkgChipProfiles
	ws.PkgHostFlags = ctx.pkgHostFlags
	ws.PkgVisibilityHidden = ctx.pkgVisibilityHidden
	ws.PkgLinkerScripts = ctx.pkgLinkerScripts
	ws.ChipProfiles = ctx.chipProfiles
	ws.StaticGlobalOptions = maps.Clone(ctx.globalOptions)
	ws.staticCollected = true
	return nil
}

func bindWorkspaceStaticFields(ctx *RuntimeContext, ws *LoadedWorkspace) {
	ctx.allOptions = ws.PkgOptions
	ctx.allKConfigs = ws.PkgKConfigs
	ctx.pkgChipProfiles = ws.PkgChipProfiles
	ctx.pkgHostFlags = ws.PkgHostFlags
	ctx.pkgVisibilityHidden = ws.PkgVisibilityHidden
	ctx.pkgLinkerScripts = ws.PkgLinkerScripts
	ctx.chipProfiles = ws.ChipProfiles
	if ws.StaticGlobalOptions != nil {
		ctx.globalOptions = maps.Clone(ws.StaticGlobalOptions)
	}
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
	resolvePreviewDerivedOptions(ctx)
	if err := applyAllConfigCallbacks(ctx); err != nil {
		return err
	}
	return updateGlobalMacroDefines(ctx)
}

func Configure(ctx *RuntimeContext) error {
	return ApplyConfigured(ctx)
}

func computeUnitKConfigPresets(ctx *RuntimeContext) {
	if ctx == nil || len(ctx.allKConfigs) == 0 {
		return
	}
	ctx.kconfigPresets = make(map[string]string, len(ctx.allKConfigs))
	for name, entries := range ctx.allKConfigs {
		if len(entries) == 0 {
			continue
		}
		preset := ""
		if ctx.Config != nil {
			preset = config.GetEntry(ctx.Config, name).SelectedPreset
		}
		if preset == "" {
			preset = entries[0].DefaultPreset()
		}
		if preset != "" {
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
	ctx.allOptions = make(map[string]map[string]*api.Option)
	ctx.allKConfigs = make(map[string][]*api.KConfigEntry)
	ws.ConfigGlobalFlags = make(map[string]api.BindGlobalFlags)
	ws.compilerIndependent = make(map[string]bool)
	ctx.pkgChipProfiles = make(map[string]api.ChipProfile)
	ctx.pkgHostFlags = make(map[string]bool)
	ctx.pkgVisibilityHidden = make(map[string]bool)
	ctx.pkgLinkerScripts = make(map[string]string)
	ctx.applyVisibilityHidden = make(map[string]bool)
	ctx.applyLinkerScripts = make(map[string]string)
	ctx.applyGlobalFlags = make(map[string]api.BindGlobalFlags)
	pkgDirs := packageSourceDirs(ctx)

	for _, name := range ctx.Resolver.GetOrder() {
		node := ctx.DepGraph.Packages[name]

		var opts map[string]*api.Option
		var entries []*api.KConfigEntry
		if node.Pkg != nil {
			res, err := api.BindEvalConfig(node.Pkg, name, pkgDirs[name].SourceDir)
			if err != nil {
				return err
			}
			ws.ConfigGlobalFlags[name] = res.Flags
			opts = res.Options
			entries = res.KConfigs
			if res.DefaultVisibilityHidden {
				ctx.pkgVisibilityHidden[name] = true
			}
			if res.HasChipProfile {
				ctx.pkgChipProfiles[name] = res.ChipProfile
			}
			if res.CompilerIndependent {
				ws.compilerIndependent[name] = true
			}
			if res.HostPackage {
				ctx.pkgHostFlags[name] = true
			}
			if res.ProvidedLinkerScript != "" {
				ctx.pkgLinkerScripts[name] = res.ProvidedLinkerScript
			}
		}

		if len(opts) > 0 {
			ctx.allOptions[name] = opts
			vlog.Verbose("  %s: %d option(s)", name, len(opts))
		}

		if len(entries) > 0 {
			if node.Source != nil && node.Source.Link != nil && node.Source.Link.LocalSource {
				return fmt.Errorf("linked package %s declares KConfig; linked sources do not support KConfig", name)
			}
			sourceDir := pkgDirs[name].SourceDir
			if node.IsLocal() && node.HasOwnGit() {
				sourceDir = ExpectedPackageSourceDir(ctx, name, node)
			}
			needsSeed := anyUnitMissingKConfigText(ctx, name) && !ws.kconfigSeeded[name]
			for _, e := range entries {
				if e.ConfigPath() == "" {
					e.SetConfigPath(".config")
				}
				if e.SrcDir() == "" {
					e.SetSrcDir(sourceDir)
				} else if !filepath.IsAbs(e.SrcDir()) {
					e.SetSrcDir(filepath.Join(sourceDir, e.SrcDir()))
				}
				if needsSeed {
					e.SeedText()
				}
			}
			if needsSeed {
				ws.kconfigSeeded[name] = true
			}
			ctx.allKConfigs[name] = entries
			vlog.Verbose("  %s: %d kconfig(s)", name, len(entries))
		}
	}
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
	ctx.applyGlobalFlags = make(map[string]api.BindGlobalFlags)
	ctx.applyVisibilityHidden = make(map[string]bool)
	ctx.applyLinkerScripts = make(map[string]string)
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
		opts := ctx.allOptions[name]
		if len(opts) == 0 {
			continue
		}

		applyVals, _ := applyEC.PackageValuesWithBase(name, globalVals)
		chip, _ := packageChipProfileFor(ctx, name, node)
		res, err := api.BindEvalApply(api.BindApplyInput{
			Package:        node.Pkg,
			Name:           name,
			Options:        opts,
			VisibleGlobals: applyEC.VisibleGlobalOptions(name),
			Values:         applyVals,
			HostPackage:    isHostPackage(ctx, name),
			ChipProfile:    chip,
		})
		if err != nil {
			return err
		}
		ctx.applyGlobalFlags[name] = res.Flags
		if res.DefaultVisibilityHidden {
			ctx.applyVisibilityHidden[name] = true
		}
		if res.ProvidedLinkerScript != "" {
			ctx.applyLinkerScripts[name] = res.ProvidedLinkerScript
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
	names := make([]string, 0, len(opts))
	for name := range opts {
		names = append(names, name)
	}
	sort.Strings(names)
	var defines []string
	definesByName := make(map[string]string)
	owners := make(map[string]string)
	for _, name := range names {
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
		optionDefines, err := opt.MacroDefines(val)
		if err != nil {
			return nil, err
		}
		for _, define := range optionDefines {
			macro, _, _ := strings.Cut(define, "=")
			if prev, exists := definesByName[macro]; exists {
				if prev != define {
					return nil, fmt.Errorf("global macro %s conflicts between options %s and %s (%q vs %q)", macro, owners[macro], name, prev, define)
				}
				continue
			}
			definesByName[macro] = define
			owners[macro] = name
			defines = append(defines, define)
		}
	}
	sort.Strings(defines)
	return defines, nil
}

func mergeGlobalOptions(ctx *RuntimeContext) error {
	return mergeGlobalOptionsFiltered(ctx, nil)
}

func mergeGlobalOptionsFiltered(ctx *RuntimeContext, needed NeededSet) error {
	mgr := toolchain.GetManager()
	var tcList []string
	if tcs, err := mgr.ListToolchains(); err == nil {
		for name := range tcs {
			tcList = append(tcList, name)
		}
		sort.Strings(tcList)
	}

	allDefs := ctx.allOptions
	if needed != nil {
		allDefs = make(map[string]map[string]*api.Option, len(needed))
		for pkgName, opts := range ctx.allOptions {
			if needed[pkgName] {
				allDefs[pkgName] = opts
			}
		}
	}

	var err error
	ctx.globalOptions, err = api.MergeGlobalOptions(allDefs, tcList)
	if err != nil {
		return fmt.Errorf("global options error: %w", err)
	}
	ctx.invalidateConfigValues()
	return nil
}

func updateGlobalMacroDefines(ctx *RuntimeContext) error {
	values := ctx.Values().BuildGlobalValues()
	defines, err := collectGlobalMacroDefines(ctx.globalOptions, values)
	if err != nil {
		return fmt.Errorf("global option macro export: %w", err)
	}
	ctx.globalMacroDefines = defines
	return nil
}

func resolveWithDefault(flagVal, configVal, defaultVal string) string {
	if flagVal != "" {
		return flagVal
	}
	if configVal != "" {
		return configVal
	}
	return defaultVal
}

func ResolveToolchainName(cfg *config.ConfigFile, flagValue, fallback string) string {
	var configTC string
	if cfg != nil && cfg.Global != nil {
		configTC = cfg.Global.Toolchain
	}
	if fallback == "" {
		fallback = toolchain.GetManager().GetDefaultToolchain()
	}
	return resolveWithDefault(flagValue, configTC, fallback)
}

func packageOptionDefsFor(ctx *RuntimeContext, pkgName string) map[string]*api.Option {
	if ctx == nil {
		return nil
	}
	return ctx.allOptions[pkgName]
}

func packageVisibilityHidden(ctx *RuntimeContext, pkgName string) bool {
	if ctx == nil {
		return false
	}
	return ctx.pkgVisibilityHidden[pkgName] || ctx.applyVisibilityHidden[pkgName]
}

func packageLinkerScript(ctx *RuntimeContext, pkgName string) string {
	if ctx == nil {
		return ""
	}
	if ld := ctx.applyLinkerScripts[pkgName]; ld != "" {
		return ld
	}
	return ctx.pkgLinkerScripts[pkgName]
}

func packageChipProfileFor(ctx *RuntimeContext, pkgName string, _ *resolver.PackageNode) (api.ChipProfile, bool) {
	if ctx != nil && ctx.pkgChipProfiles != nil {
		if p, ok := ctx.pkgChipProfiles[pkgName]; ok && p.Name != "" {
			return p, true
		}
	}
	return api.ChipProfile{}, false
}

func isCompilerIndependent(ctx *RuntimeContext, name string) bool {
	return ctx != nil && ctx.ws != nil && ctx.ws.compilerIndependent[name]
}

func isHostPackage(ctx *RuntimeContext, pkgName string) bool {
	if ctx != nil && ctx.pkgHostFlags != nil {
		return ctx.pkgHostFlags[pkgName]
	}
	return false
}

func GetToolchain(cfg *config.ConfigFile, toolchainFlag, fallback string) (*toolchain.Toolchain, string, error) {
	mgr := toolchain.GetManager()
	tcName := ResolveToolchainName(cfg, toolchainFlag, fallback)
	tc, err := mgr.SelectToolchain(tcName)
	if err != nil {
		return nil, tcName, err
	}
	return tc, tcName, nil
}
