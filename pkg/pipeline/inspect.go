package pipeline

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/spock2300/vmake/internal/scriptcall"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/config"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/repo"
	"github.com/spock2300/vmake/pkg/resolver"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type Inspection struct {
	Axes                 api.BuildAxes
	TcName               string
	Tc                   *toolchain.Toolchain
	defaultToolDemand    build.ToolDemand
	defaultToolLimit     build.ToolDemand
	GlobalValues         map[string]any
	GlobalCFlags         []string
	GlobalCxxFlags       []string
	GlobalLdFlags        []string
	GlobalLinks          []string
	GlobalMacroDefines   []string
	Tools                *build.ResolvedTools
	needed               NeededSet
	GlobalFlagsHash      string
	pkgDirs              map[string]*api.PkgDirs
	layouts              map[string]*build.PackageLayout
	hostLayoutInputs     map[string]layoutInput
	session              *build.Session
	packageToolchains    map[string]*toolchain.Toolchain
	packageValues        map[string]map[string]any
	packagePlatforms     map[string]api.Platform
	packageOptionDefs    map[string]map[string]*api.Option
	packageRejectRules   map[string][]api.BindRejectRule
	packageUnitRequires  map[string][]api.BindUnitRequire
	packageDerivedFrom   map[string]map[string]string
	packageExplicitScope map[string]map[string]string
	packageSourceDirs    map[string]string
	globalOptions        map[string]*api.Option
	packageFacts         map[string]PackageFacts
	containers           []ContainerFacts
	packageTargets       map[string][]TargetFacts
	packageInstalls      map[string][]api.InstallItem
	diagnostics          []Diagnostic
	visibilityViolations []VisibilityViolation
	declarations         *declarationSet
	graphErr             error
	ctx                  *RuntimeContext
	effective            *config.EffectiveConfig
	targetsDeclared      bool

	Root                   string
	ConfigFile             string
	ConfigSHA256           string
	CompileDatabase        string
	BuildReport            string
	TestReport             string
	InstallPrefix          string
	InstallManifest        string
	CompileDatabasePresent bool
	BuildReportPresent     bool
	TestReportPresent      bool
	Overrides              map[string]any

	names   []string
	nameSet map[string]bool
}

func ExpectedPackageSourceDir(ctx *RuntimeContext, name string, node *resolver.PackageNode) string {
	if ctx == nil {
		return ""
	}
	return packageSourceTree(ctx, name, node)
}

func IsPackageSourcePresent(ctx *RuntimeContext, name string, node *resolver.PackageNode) bool {
	dir := ExpectedPackageSourceDir(ctx, name, node)
	if dir == "" {
		return false
	}
	entries, err := os.ReadDir(dir)
	return err == nil && len(entries) > 0
}

type InspectOptions struct {
	deferHostCompiler      bool
	SkipUnresolvedPackages bool
	FilterDeps             bool
	// FreezeDeps seals the filtered graph for the rest of this invocation.
	// Commands that inspect before cleaning/building should set it so repeated
	// inspection does not re-filter dependencies or observe a different set.
	FreezeDeps         bool
	Facts              bool
	IncludeAll         bool
	ConfigOnly         bool
	ReadOnly           bool
	StaticReadiness    bool
	PluginFlagsUnknown bool
	BuildReport        string
	TestReport         string
	// Overrides echoes the effective --set values in the model.
	Overrides map[string]any
}

func Inspect(ctx *RuntimeContext) (*Inspection, error) {
	return InspectWithOptions(ctx, InspectOptions{})
}

func InspectWithOptions(ctx *RuntimeContext, opts InspectOptions) (*Inspection, error) {
	if ctx == nil {
		return nil, fmt.Errorf("project dependency graph is not initialized")
	}
	return inspectWithSession(ctx, nil, opts, build.NewSession(ctx.Context))
}

func inspectWithSession(ctx *RuntimeContext, pre *buildPrelude, opts InspectOptions, session *build.Session) (_ *Inspection, err error) {
	defer scriptcall.Recover(&err)
	if pre == nil {
		pre, err = prepareInspectUnit(ctx, opts)
		if err != nil {
			return nil, err
		}
	}
	if !opts.ConfigOnly && !opts.ReadOnly {
		pre.tools, err = opts.probeInspectionTools(session, pre.cfg.Tc, pre.cfg.Platform, pre.cfg.toolDemand)
		if err != nil {
			return nil, err
		}
	}
	var layoutsFor NeededSet
	if opts.FilterDeps {
		layoutsFor = pre.needed
	}
	return inspectPreparedUnit(ctx, pre, opts, session, layoutsFor)
}

func inspectPreparedUnit(ctx *RuntimeContext, pre *buildPrelude, opts InspectOptions, session *build.Session, layoutsFor NeededSet) (*Inspection, error) {
	globalCFlags := pre.rawGlobalFlags[0]
	globalCxxFlags := pre.rawGlobalFlags[1]
	globalLdFlags := pre.rawGlobalFlags[2]
	globalLinks := pre.rawGlobalFlags[3]

	root := ""
	if ctx.Paths != nil {
		root = ctx.Paths.ProjectDir
	}
	installPrefix := filepath.Join(root, "install")
	pkgDirs := packageSourceDirs(ctx)
	names := make([]string, 0, len(ctx.DepGraph.Packages))
	nameSet := make(map[string]bool, len(ctx.DepGraph.Packages))
	layouts := make(map[string]*build.PackageLayout)
	hostLayoutInputs := make(map[string]layoutInput)
	packageToolchains := make(map[string]*toolchain.Toolchain)
	packageValues := make(map[string]map[string]any)
	packagePlatforms := make(map[string]api.Platform)
	packageOptionDefs := make(map[string]map[string]*api.Option)
	packageRejectRules := make(map[string][]api.BindRejectRule)
	packageUnitRequires := make(map[string][]api.BindUnitRequire)
	packageSourceDirs := make(map[string]string)
	packageFacts := make(map[string]PackageFacts)
	sourceDiagnostics := make(map[string]Diagnostic)
	var filterNeeded NeededSet
	if opts.FilterDeps {
		filterNeeded = pre.needed
	}
	allPkgOptions := collectAllPkgOptions(ctx, filterNeeded)
	inspectEC := evaluateForPackages(ctx, filterNeeded)

	for _, name := range ctx.packageOrder() {
		node := ctx.DepGraph.Packages[name]
		if node == nil || node.Source == nil {
			continue
		}
		names = append(names, name)
		nameSet[name] = true
		packageOptionDefs[name] = ctx.PackageOptions(name)
		if rules := ctx.facts().rejectRules[name]; len(rules) > 0 {
			packageRejectRules[name] = api.BindCloneRejectRules(rules)
		}
		if reqs := ctx.facts().unitRequires[name]; len(reqs) > 0 {
			packageUnitRequires[name] = api.BindCloneUnitRequires(reqs)
		}
		if opts.Facts {
			facts := PackageFacts{
				Kind:          node.SourceKind().String(),
				Container:     node.Container,
				NativeVersion: nativeSelected(ctx, node),
				PackageDir:    packageRecipeDir(ctx, name, node),
				SrcDir:        packageSourceTree(ctx, name, node),
				SourcePresent: IsPackageSourcePresent(ctx, name, node),
				Deps:          dedupeStrings(ctx.packageDeps(name)),
			}
			if node.IsLocal() && node.Source.Dir != "" {
				if rel, err := filepath.Rel(root, node.Source.Dir); err == nil {
					facts.Path = filepath.ToSlash(rel)
				}
				if node.HasOwnGit() {
					applyOwnGitMetadata(ctx, name, node, &facts, true)
				}
			} else {
				remoteMetadata(ctx, name, node, &facts)
			}
			if node.Pkg != nil {
				facts.Description = node.Pkg.Description()
			}
			facts.Host = isHostPackage(ctx, name)
			packageFacts[name] = facts
			if (pre.needed[name] || pre.sourceNeeded[name]) && !facts.SourcePresent {
				url, version := sourceReference(ctx, name, node, facts)
				sourceDiagnostics[name] = Diagnostic{
					Severity: "warning",
					Code:     "VMAKE_W_SOURCE_MISSING",
					Message:  sourceMissingMessage(name, url, version),
					Package:  name,
				}
			}
		}
		if len(ctx.facts().options[name]) > 0 {
			packageValues[name] = inspectEC.DisplayPackageValuesWithBase(name, pre.cfg.GlobalValues)
		}
		if plat, pErr := inspectEC.PackagePlatformWithBase(name, pre.cfg.GlobalValues); pErr == nil {
			packagePlatforms[name] = plat
		}
		if layoutsFor != nil && !layoutsFor[name] {
			delete(pkgDirs, name)
			continue
		}
		tcName := inspectEC.PackageToolchainWithDefault(name, pre.cfg.TcName)
		demand := packageToolDemand(ctx, name)
		skippable := opts.SkipUnresolvedPackages && tcName != pre.cfg.TcName
		tc, tools, err := opts.inspectPackageTools(session, name, tcName, packagePlatforms[name], demand)
		if err != nil {
			if skippable {
				delete(pkgDirs, name)
				vlog.Info("  %v; skipping package", err)
				continue
			}
			return nil, err
		}
		if opts.ConfigOnly {
			continue
		}
		packageToolchains[name] = tc
		if tools == nil || (opts.PluginFlagsUnknown && opts.ReadOnly) {
			if facts := packageFacts[name]; facts.SourcePresent {
				packageSourceDirs[name] = facts.SrcDir
			}
			continue
		}
		pkgOptions := allPkgOptions[name]
		flagsHash := packageFlagsHash(ctx, pre.globalFlagsHash, name, node)
		configHash, err := packageKConfigHash(ctx, name)
		if err != nil {
			return nil, err
		}
		// markNotReady records the package's layout as "exists but is not
		// materialized yet", which is the only state that can express an
		// unknown build key without inventing one.
		markNotReady := func() {
			sourceDir := ""
			if dirs := pkgDirs[name]; dirs != nil {
				sourceDir = dirs.SourceDir
			}
			if demand == build.HostCompilerOptional {
				hostLayoutInputs[name] = layoutInput{SourceDir: sourceDir, Platform: packagePlatforms[name]}
			}
			layout := build.PackageLayout{Dirs: api.PkgDirs{SourceDir: sourceDir}, Platform: packagePlatforms[name], Ready: false}
			pkgDirs[name] = &layout.Dirs
			layouts[name] = &layout
		}
		applyLayout := func(in layoutInput) error {
			layout, err := layoutFor(in)
			if err != nil {
				return err
			}
			if demand == build.HostCompilerOptional {
				hostLayoutInputs[name] = in
			}
			pkgDirs[name] = &layout.Dirs
			layouts[name] = &layout
			return nil
		}
		axesKey := pre.cfg.axesKey()
		if isHostPackage(ctx, name) {
			axesKey = api.BuildAxesKeySignature(api.BindHostBuildAxes())
		}
		spec := packageSourceSpec(ctx, name, node)
		if node.IsLocal() {
			sourceLink := ""
			if node.HasOwnGit() {
				if spec.Kind == repo.SourceSpecInPlace {
					sourceLink = spec.InPlace
					packageSourceDirs[name] = spec.InPlace
				} else if srcDir := packageSourceTree(ctx, name, node); srcDir != "" && IsPackageSourcePresent(ctx, name, node) {
					packageSourceDirs[name] = srcDir
				} else {
					markNotReady()
					continue
				}
			}
			commit, err := existingLocalSourceCommit(ctx, name, node)
			if err != nil {
				return nil, err
			}
			if err := applyLayout(layoutInput{
				Local:     true,
				SourceDir: node.Source.Dir,
				CCKey:     tools.CCKey(),
				AxesKey:   axesKey,
				Options:   pkgOptions,
				Facts:     LayoutFacts{Commit: commit, SourceLink: sourceLink, FlagsHash: flagsHash, KConfigHash: configHash},
				Platform:  packagePlatforms[name],
				Ready:     true,
			}); err != nil {
				return nil, err
			}
			continue
		}
		recipeDir := packageRecipeDir(ctx, name, node)
		if info, err := os.Stat(recipeDir); err != nil || !info.IsDir() {
			markNotReady()
			continue
		}
		var (
			version string
			commit  string
			ok      bool
		)
		store := ctx.sourceStore()
		if node.IsNative() {
			version, commit, ok = containerVersionKey(ctx, node.Container, ctx.DepGraph.Containers[node.Container])
			if !ok || commit == "" {
				markNotReady()
				continue
			}
			if node.HasOwnGit() {
				if spec.Kind == repo.SourceSpecInPlace {
					version = joinVersion(version, resolver.LocalLinkVersion)
					commit = sourceCommitKey(commit, spec.Commit)
				} else {
					srcTree := packageSourceTree(ctx, name, node)
					if info, err := os.Stat(srcTree); err != nil || !info.IsDir() {
						markNotReady()
						continue
					}
					sourceCommit := store.CommitFor(spec.Key)
					if sourceCommit == "" {
						markNotReady()
						continue
					}
					srcVer, _, _ := sourceVersionKey(ctx, name, node)
					version = joinVersion(version, srcVer)
					commit = sourceCommitKey(commit, sourceCommit)
				}
			}
		} else {
			version, commit, ok = sourceVersionKey(ctx, name, node)
			if !ok || commit == "" {
				markNotReady()
				continue
			}
		}
		patchHash, err := patchHashForNode(name, node)
		if err != nil {
			return nil, err
		}
		sourceLink := ""
		if node.Source.Link != nil {
			sourceLink = node.Source.Link.Path
		}
		if err := applyLayout(layoutInput{
			SourceDir:  recipeDir,
			OutputBase: store.OutputDir(name),
			CCKey:      tools.CCKey(),
			AxesKey:    axesKey,
			Options:    pkgOptions,
			Facts:      LayoutFacts{Version: version, Commit: commit, FlagsHash: flagsHash, PatchHash: patchHash, SourceLink: sourceLink, KConfigHash: configHash},
			Platform:   packagePlatforms[name],
			Ready:      true,
		}); err != nil {
			return nil, err
		}
		if node.IsNative() && node.HasOwnGit() {
			packageSourceDirs[name] = packageSourceTree(ctx, name, node)
		}
	}

	for name := range nameSet {
		if packageSourceDirs[name] != "" {
			continue
		}
		node := ctx.DepGraph.Packages[name]
		if dirs := pkgDirs[name]; dirs != nil && dirs.SourceDir != "" {
			packageSourceDirs[name] = dirs.SourceDir
		} else if node != nil && node.Source != nil {
			if node.Source.Link != nil {
				packageSourceDirs[name] = node.Source.Link.Path
			} else {
				packageSourceDirs[name] = node.Source.Dir
			}
		}
	}
	diagnostics := make([]Diagnostic, 0, len(sourceDiagnostics))
	for _, name := range slices.Sorted(maps.Keys(sourceDiagnostics)) {
		diagnostics = append(diagnostics, sourceDiagnostics[name])
	}
	inspection := &Inspection{
		ctx:                 ctx,
		effective:           inspectEC,
		Root:                root,
		ConfigFile:          configFileFor(root, ctx.ConfigPath),
		ConfigSHA256:        ctx.ConfigDigest,
		CompileDatabase:     filepath.Join(root, "build", "compile_commands.json"),
		BuildReport:         opts.BuildReport,
		TestReport:          opts.TestReport,
		InstallPrefix:       installPrefix,
		InstallManifest:     filepath.Join(installPrefix, "manifest.json"),
		Overrides:           maps.Clone(opts.Overrides),
		diagnostics:         diagnostics,
		packageFacts:        packageFacts,
		containers:          collectContainerFacts(ctx, unionNeededSets(pre.needed, pre.sourceNeeded)),
		Axes:                pre.cfg.Axes,
		TcName:              pre.cfg.TcName,
		Tc:                  pre.cfg.Tc,
		defaultToolDemand:   pre.cfg.toolDemand,
		defaultToolLimit:    pre.cfg.defaultCompilerLimit,
		GlobalValues:        pre.cfg.GlobalValues,
		GlobalCFlags:        globalCFlags,
		GlobalCxxFlags:      globalCxxFlags,
		GlobalLdFlags:       globalLdFlags,
		GlobalLinks:         globalLinks,
		GlobalMacroDefines:  append([]string(nil), ctx.globalMacroDefines...),
		Tools:               pre.tools,
		needed:              pre.needed,
		GlobalFlagsHash:     pre.globalFlagsHash,
		pkgDirs:             pkgDirs,
		layouts:             layouts,
		hostLayoutInputs:    hostLayoutInputs,
		session:             session,
		packageToolchains:   packageToolchains,
		packageValues:       packageValues,
		packagePlatforms:    packagePlatforms,
		packageOptionDefs:   packageOptionDefs,
		packageRejectRules:  packageRejectRules,
		packageUnitRequires: packageUnitRequires,
		packageSourceDirs:   packageSourceDirs,
		globalOptions:       ctx.GlobalOptions(),
		names:               names,
		nameSet:             nameSet,
	}
	inspection.CompileDatabasePresent = pathExists(inspection.CompileDatabase)
	inspection.BuildReportPresent = pathExists(inspection.BuildReport)
	inspection.TestReportPresent = pathExists(inspection.TestReport)
	inspection.populateConfigProvenance()
	return inspection, nil
}

func (in *Inspection) populateConfigProvenance() {
	if in == nil || in.effective == nil {
		return
	}
	allDerived := in.effective.DerivedOwners()
	in.packageExplicitScope = make(map[string]map[string]string)
	in.packageDerivedFrom = make(map[string]map[string]string)
	for _, name := range in.names {
		defs := in.packageOptionDefs[name]
		if len(defs) == 0 {
			continue
		}
		if exp := in.effective.PackageExplicitScopes(name); len(exp) > 0 {
			in.packageExplicitScope[name] = exp
		}
		if owners := allDerived[name]; len(owners) > 0 {
			filtered := make(map[string]string)
			for optName, owner := range owners {
				if owner == "" || in.packageExplicitScope[name][optName] != "" {
					continue
				}
				if opt := defs[optName]; opt != nil && !opt.IsGlobal() {
					filtered[optName] = owner
				}
			}
			if len(filtered) > 0 {
				in.packageDerivedFrom[name] = filtered
			}
		}
	}
}

// PackageView is the per-package projection of an Inspection: everything a
// consumer needs about one package, joined once instead of per caller.
type PackageView struct {
	Name      string
	Dirs      *api.PkgDirs
	Layout    *build.PackageLayout
	Toolchain *toolchain.Toolchain
	Values    map[string]any
	Platform  *api.Platform
	Needed    bool
	Skipped   bool

	optionDefs    map[string]*api.Option
	rejectRules   []api.BindRejectRule
	unitRequires  []api.BindUnitRequire
	derivedFrom   map[string]string
	explicitScope map[string]string
	globalOptions map[string]*api.Option
	globalValues  map[string]any
	sourceDir     string
}

// OptionDefs returns the options this package declares.
func (v PackageView) OptionDefs() map[string]*api.Option {
	return api.BindCloneOptions(v.optionDefs)
}

func (v PackageView) RejectRules() []api.BindRejectRule {
	return api.BindCloneRejectRules(v.rejectRules)
}

func (v PackageView) UnitRequires() []api.BindUnitRequire {
	return api.BindCloneUnitRequires(v.unitRequires)
}

func (v PackageView) DerivedFrom() map[string]string {
	return maps.Clone(v.derivedFrom)
}

func (v PackageView) ExplicitScope() map[string]string {
	return maps.Clone(v.explicitScope)
}

// OptionValues projects the package's option values under the requested
// profile. The two profiles differ by design; see OptionProfile.
func (v PackageView) OptionValues(profile OptionProfile) []OptionValue {
	return OptionProjection{
		Values:       v.Values,
		Defs:         v.optionDefs,
		GlobalDefs:   v.globalOptions,
		GlobalValues: v.globalValues,
	}.Project(profile)
}

// SourceDir is the package's source directory, falling back to the linked tree
// or the resolved source for a package whose layout is not ready.
func (v PackageView) SourceDir() string { return v.sourceDir }

// Packages returns the inspected package names sorted by name, which is the
// order the documented project model reports.
func (in *Inspection) Packages() []string {
	names := in.Order()
	slices.Sort(names)
	return names
}

// Order returns the inspected package names in resolution order. Renderers
// that print a tree keep the resolver's order.
func (in *Inspection) Order() []string {
	if in == nil {
		return nil
	}
	if in.names != nil {
		return append([]string(nil), in.names...)
	}
	names := in.derivedNames()
	slices.Sort(names)
	return slices.Compact(names)
}

// GlobalOptionDefs returns the project's global option definitions.
func (in *Inspection) GlobalOptionDefs() map[string]*api.Option {
	if in == nil {
		return nil
	}
	return api.BindCloneOptions(in.globalOptions)
}

func (in *Inspection) derivedNames() []string {
	if in == nil {
		return nil
	}
	names := make([]string, 0, len(in.pkgDirs)+len(in.needed))
	for name := range in.pkgDirs {
		names = append(names, name)
	}
	for name := range in.layouts {
		names = append(names, name)
	}
	for name := range in.packageToolchains {
		names = append(names, name)
	}
	for name := range in.packageValues {
		names = append(names, name)
	}
	for name := range in.packagePlatforms {
		names = append(names, name)
	}
	for name := range in.needed {
		names = append(names, name)
	}
	return names
}

// knowsPackage reports whether the inspection has a record for name. A
// hand-built Inspection carries no index, so membership is derived from its
// maps instead.
func (in *Inspection) knowsPackage(name string) bool {
	if in.nameSet != nil {
		return in.nameSet[name]
	}
	return slices.Contains(in.derivedNames(), name)
}

// Needed returns the inspected package set. A nil set means the inspection ran
// without a filter and every resolved package is reported.
func (in *Inspection) Needed() NeededSet {
	if in == nil {
		return nil
	}
	return in.needed
}

// PkgInfo projects the view into the build package's value: the layout
// conversion when the inspection resolved one, else a directory-only entry.
func (v PackageView) PkgInfo() *build.PkgInfo {
	if v.Layout != nil {
		return v.Layout.PkgInfo()
	}
	dirs := api.PkgDirs{}
	if v.Dirs != nil {
		dirs = *v.Dirs
	}
	return build.NewPkgInfo(dirs, "")
}

// Package returns the view for a package the inspection knows about. ok is
// false for an unknown name; view.Skipped reports that the package was skipped
// (it has no directories), which keeps "skipped" distinct from "absent".
func (in *Inspection) Package(name string) (PackageView, bool) {
	if in == nil || !in.knowsPackage(name) {
		return PackageView{}, false
	}
	dirs := in.pkgDirs[name]
	view := PackageView{
		Name:          name,
		Dirs:          dirs,
		Layout:        in.layouts[name],
		Toolchain:     in.packageToolchains[name],
		Values:        in.packageValues[name],
		Needed:        in.needed[name],
		Skipped:       dirs == nil,
		optionDefs:    in.packageOptionDefs[name],
		rejectRules:   in.packageRejectRules[name],
		unitRequires:  in.packageUnitRequires[name],
		derivedFrom:   in.packageDerivedFrom[name],
		explicitScope: in.packageExplicitScope[name],
		globalOptions: in.globalOptions,
		globalValues:  in.GlobalValues,
		sourceDir:     in.packageSourceDirs[name],
	}
	if platform, ok := in.packagePlatforms[name]; ok {
		view.Platform = &platform
	}
	return view, true
}
