package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/spock2300/vmake/internal/gosrc"
	quietpkg "github.com/spock2300/vmake/internal/quiet"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/resolver"
	"github.com/spock2300/vmake/pkg/version"
)

func (app *cliApp) newDoctorCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Diagnose host capabilities and build.go patterns",
		Long: `Reports optional symbolic-link support, the Git for Windows userland, make,
and the selected C toolchain. Scans build.go files in the current project for patterns that currently work
but may become errors in future vmake versions:

  - [autoWire] Package declares dependencies but its targets don't call
    AddDeps or UseRequires. AddRequires only resolves and fetches the package;
    it does not create target build edges. Add explicit AddDeps("pkg:target")
    or UseRequires() to each target that links the dependency.

  - [noRoot] Multi-package workspace has neither "roots" in vmake.json nor a
    root build.go. Declare "roots": ["//<entry>"] in vmake.json to make the
    build entry points explicit.`,
		Run: func(cmd *cobra.Command, args []string) {
			app.runDoctor()
		},
	}
	app.addConfigFlag(cmd)
	cmd.Flags().StringVar(&app.toolchainFlag, "toolchain", "", "toolchain to diagnose (default: active config, chip PreferredToolchain, or host)")
	cmd.RegisterFlagCompletionFunc("toolchain", app.completeToolchain)
	return cmd
}

type doctorFinding struct {
	Severity string `json:"severity"`
	Category string `json:"category"`
	File     string `json:"file"`
	Message  string `json:"message"`
}

func newDoctorFinding(severity, category, file, message string) doctorFinding {
	return doctorFinding{Severity: severity, Category: category, File: file, Message: message}
}

func (app *cliApp) runDoctor() {
	startDir, err := os.Getwd()
	if err != nil {
		fatalMsg("getwd: %v", err)
	}

	workDir := startDir
	if projectDir := app.findProjectDirSoft(); projectDir != "" {
		workDir = projectDir
	}
	cfg, cfgPath, err := config.LoadProjectWithOverride(workDir, app.configFlag)
	if err != nil {
		fatalMsg("load project config: %v", err)
	}
	resolvedCfg, resErr := config.ResolveProjectConfig(workDir, cfgPath, cfg)
	if resErr == nil && !resolvedCfg.MultiUnit && len(resolvedCfg.Units) == 1 {
		cfg = resolvedCfg.Units[0].Config
	}
	nested := checkNestedProjectMarker(workDir, app.projectOverride)
	entries, err := pipeline.ScanPackages(workDir)
	if err != nil {
		fatalMsg("scan: %v", err)
	}
	sources := make([]buildscript.Source, 0, len(entries))
	for _, entry := range entries {
		sources = append(sources, *buildscript.NewSource(entry.Name, filepath.Join(entry.Dir, "build.go"), entry.Dir, false))
	}
	targets := app.resolveDoctorToolchains(workDir, cfg, resolvedCfg, nested, sources)
	findings := checkHostPlatform()
	checkedMake := make(map[string]bool)
	showUnits := len(targets) > 1
	for _, target := range targets {
		unitSuffix := ""
		if showUnits && len(target.Units) > 0 {
			unitSuffix = " (units: " + strings.Join(target.Units, ", ") + ")"
		}
		if target.Err != nil || target.Conflict != "" {
			category, msg := "toolchain", target.Conflict
			if target.Err != nil {
				category, msg = "config", target.Err.Error()
			}
			if len(target.Units) > 0 {
				msg = fmt.Sprintf("unit %s: %s", strings.Join(target.Units, ", "), msg)
			}
			findings = append(findings, newDoctorFinding("error", category, "", msg))
			continue
		}
		tc, tcErr := app.toolchainManager().GetToolchain(target.Name)
		if tcErr != nil {
			findings = append(findings, newDoctorFinding("error", "toolchain", "", tcErr.Error()+unitSuffix))
			continue
		}
		findings = append(findings, checkToolchain(tc, unitSuffix, checkedMake)...)
	}
	for _, dir := range globalSkillPaths() {
		findings = append(findings, checkInstalledSkill(dir)...)
	}
	findings = append(findings, nested...)
	findings = append(findings, checkDoctorProjectConfigs(workDir)...)

	manifest, _, manifestErr := buildscript.LoadManifest(workDir)
	if manifestErr != nil {
		findings = append(findings, newDoctorFinding("error", "manifest", filepath.Join(workDir, buildscript.ManifestFileName), manifestErr.Error()))
	} else if manifest != nil {
		findings = append(findings, checkManifestScriptExports(workDir, manifest)...)
		findings = append(findings, checkScriptExportsV2Migration(workDir, manifest)...)
	}

	isPureScriptContainer := manifest != nil && manifest.Script != nil &&
		(strings.TrimSpace(manifest.Script.Module) != "" || len(manifest.Script.Exports) > 0)

	if len(sources) == 0 {
		reportDoctorFindings(workDir, findings)
		if !isPureScriptContainer {
			fatalMsg("no build.go files found")
		}
		return
	}

	hasRootBuildGo := false
	for _, src := range sources {
		if src.Name == api.LocalContainerID || filepath.Clean(src.Dir) == filepath.Clean(workDir) {
			hasRootBuildGo = true
		}
		findings = append(findings, checkAutoWire(src)...)
		if hasSetRoot(src) {
			findings = append(findings, newDoctorFinding("error", "deprecated", src.Path, `SetRoot() was removed in VMake 2.0; declare "roots" in vmake.json instead`))
		}
		findings = append(findings, checkSourceV2Migration(src)...)
	}

	explicitRoots := manifest != nil && (len(manifest.Roots) > 0 || len(manifest.DevRoots) > 0)
	cfgRoots := cfg != nil && (cfg.Root != "" || len(cfg.Roots) > 0 || cfg.IsMultiUnit())
	if !explicitRoots && !cfgRoots && !hasRootBuildGo && len(sources) > 1 {
		findings = append(findings, newDoctorFinding("warn", "noRoot", "", `multi-package workspace has no "roots" in vmake.json and no root build.go; declare "roots" in vmake.json to make entry points explicit`))
	}

	reportDoctorFindings(workDir, findings)
}

func checkDoctorProjectConfigs(workDir string) []doctorFinding {
	var findings []doctorFinding
	for _, info := range config.ValidateProjectConfigFiles(workDir) {
		if info.Error != nil {
			file := info.Path
			if file == "" {
				file = filepath.Join(workDir, filepath.FromSlash(info.Name))
			}
			findings = append(findings, newDoctorFinding("error", "config", file, info.Error.Error()))
		}
	}
	return findings
}

func checkNestedProjectMarker(workDir, override string) []doctorFinding {
	enclosing, ok := shadowedEnclosingRoot(workDir, override)
	if !ok {
		return nil
	}
	marker := filepath.Join(workDir, ".vmake")
	return []doctorFinding{newDoctorFinding("warn", "nestedProjectMarker", marker,
		fmt.Sprintf("current directory %s has its own .vmake marker, so vmake selected it as the project root instead of the enclosing project root %s; run vmake -C %s ... or remove %s; this nested marker shadows the project root", workDir, enclosing, enclosing, marker))}
}

func reportDoctorFindings(workDir string, findings []doctorFinding) {
	errors := 0
	warns := 0
	for _, f := range findings {
		prefix := ""
		if f.File != "" {
			rel, err := filepath.Rel(workDir, f.File)
			if err == nil && !strings.HasPrefix(rel, "..") {
				prefix = rel + ": "
			} else {
				prefix = f.File + ": "
			}
		}
		vlog.Info("[%s] %s%s (%s)", f.Severity, prefix, f.Message, f.Category)

		switch f.Severity {
		case "error":
			errors++
		case "warn":
			warns++
		}
	}

	vlog.Info("")
	if errors == 0 && warns == 0 {
		vlog.Info("OK: no issues")
		return
	}
	vlog.Info("Summary: %d error(s), %d warning(s)", errors, warns)
	if errors > 0 {
		exitWithCode(1)
	}
}

func checkInstalledSkill(dir string) []doctorFinding {
	if _, err := os.Stat(filepath.Join(dir, "SKILL.md")); err != nil {
		return nil
	}
	skillErr := func(msg string) []doctorFinding {
		return []doctorFinding{newDoctorFinding("error", "skill", dir, msg)}
	}
	m, err := readSkillManifest(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return skillErr("installed vmake skill has no version record; run vmake skill install")
		}
		return skillErr(fmt.Sprintf("cannot read the installed vmake skill version: %v; run vmake skill install", err))
	}
	if m.SchemaVersion != 1 || m.SkillDigest == "" {
		return skillErr("installed vmake skill has an invalid version record; run vmake skill install")
	}
	digest, err := embeddedSkillDigest()
	if err != nil {
		return skillErr(fmt.Sprintf("cannot compute the embedded skill digest: %v", err))
	}
	if m.SkillDigest != digest {
		if m.Version == version.Version && m.Commit == version.GitCommit {
			return skillErr("installed vmake skill content does not match this vmake binary; run vmake skill install")
		}
		return skillErr(fmt.Sprintf("installed vmake skill does not match this vmake binary (installed by %s %s, running %s %s); run vmake skill install",
			m.Version, m.Commit, version.Version, version.GitCommit))
	}
	return []doctorFinding{newDoctorFinding("ok", "skill", dir, "installed vmake skill matches "+version.Version)}
}

func checkAutoWire(src buildscript.Source) []doctorFinding {
	files := sourceNonTestGoFiles(src)
	if len(files) == 0 {
		return nil
	}
	var (
		hasRequires     bool
		hasTargetEdge   bool
		hasNonVoidKind  bool
		hasBuildAction  bool
		targetCalls     int
		voidSetKindCall int
	)
	for _, file := range files {
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil || parsed == nil {
			continue
		}
		importedPkgs := make(map[string]bool)
		for _, imp := range parsed.Imports {
			if pathVal, uerr := strconv.Unquote(imp.Path.Value); uerr == nil {
				localName := filepath.Base(pathVal)
				if imp.Name != nil && imp.Name.Name != "" {
					localName = imp.Name.Name
				}
				if localName != "_" && localName != "." {
					importedPkgs[localName] = true
				}
			}
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel == nil {
				return true
			}
			if pkgIdent, ok := sel.X.(*ast.Ident); ok && importedPkgs[pkgIdent.Name] {
				return true
			}
			switch sel.Sel.Name {
			case "AddRequires", "AddRequiresIf", "AddRequiresBy":
				hasRequires = true
			case "AddDeps", "AddPrivateDeps", "AddObjectInputs", "UseRequires", "UseTargetOutput", "UseOptionalTargetOutput":
				hasTargetEdge = true
			case "Target":
				targetCalls++
			case "AddFiles", "SetBuildFunc", "SetPrebuilt", "ImportExternalBuildPlan":
				hasBuildAction = true
			case "SetKind":
				if len(call.Args) == 1 && isTargetVoidExpr(call.Args[0]) {
					voidSetKindCall++
				} else {
					hasNonVoidKind = true
				}
			}
			return true
		})
	}
	hasBuildableTarget := hasNonVoidKind || hasBuildAction || targetCalls > voidSetKindCall
	if !hasRequires || hasTargetEdge || !hasBuildableTarget {
		return nil
	}
	return []doctorFinding{newDoctorFinding("warn", "autoWire", src.Path, "package uses AddRequires but targets have no AddDeps, UseRequires, or UseTargetOutput; AddRequires does not create target build edges")}
}

func isTargetVoidExpr(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.SelectorExpr:
		return e.Sel != nil && e.Sel.Name == "TargetVoid"
	case *ast.Ident:
		return e.Name == "TargetVoid"
	default:
		return false
	}
}

func sourceNonTestGoFiles(src buildscript.Source) []string {
	if src.Dir != "" {
		if files, err := gosrc.ListGoFiles(src.Dir); err == nil {
			out := make([]string, 0, len(files))
			for _, f := range files {
				if !strings.HasSuffix(f, "_test.go") {
					out = append(out, f)
				}
			}
			return out
		}
	}
	if src.Path != "" {
		return []string{src.Path}
	}
	return nil
}

func (app *cliApp) resolveDoctorToolchains(workDir string, cfg *config.ConfigFile, resolvedCfg *config.ResolvedProjectConfig, nested []doctorFinding, sources []buildscript.Source) []pipeline.DoctorToolchainTarget {
	if app.toolchainFlag != "" {
		return []pipeline.DoctorToolchainTarget{{Name: app.toolchainFlag}}
	}
	isMultiUnit := resolvedCfg != nil && resolvedCfg.MultiUnit
	if !isMultiUnit && cfg != nil && cfg.Global != nil && cfg.Global.Toolchain != "" {
		return []pipeline.DoctorToolchainTarget{{Name: cfg.Global.Toolchain}}
	}
	if len(nested) == 0 && len(sources) > 0 {
		if targets, ok := app.resolveDoctorTargetsReadOnly(workDir); ok && len(targets) > 0 {
			return targets
		}
	}
	return pipeline.ResolveDoctorToolchainsFromConfigFor(app.toolchainManager(), resolvedCfg, cfg)
}

func (app *cliApp) resolveDoctorTargetsReadOnly(workDir string) ([]pipeline.DoctorToolchainTarget, bool) {
	defer quietpkg.Enter(quietpkg.ProbeSilent)()

	ctx, err := app.openProject(projectOptions{
		root:           workDir,
		policy:         &resolver.LockPolicy{Offline: true, DryRun: true},
		skipGitignore:  true,
		noStorageLocks: true,
	})
	if err != nil {
		return nil, false
	}
	defer closeProject(ctx)
	return pipeline.ResolveDoctorToolchains(ctx), true
}

func hasSetRoot(src buildscript.Source) bool {
	for _, file := range sourceNonTestGoFiles(src) {
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil || parsed == nil {
			continue
		}
		found := false
		ast.Inspect(parsed, func(n ast.Node) bool {
			if found {
				return false
			}
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel == nil || sel.Sel.Name != "SetRoot" {
				return true
			}
			if len(call.Args) == 0 {
				found = true
				return false
			}
			if len(call.Args) == 1 {
				if ident, ok := call.Args[0].(*ast.Ident); ok && (ident.Name == "true" || ident.Name == "false") {
					found = true
					return false
				}
			}
			return true
		})
		if found {
			return true
		}
	}
	return false
}

func checkManifestScriptExports(workDir string, manifest *buildscript.Manifest) []doctorFinding {
	issues := manifest.ValidateScriptExports(workDir)
	if len(issues) == 0 {
		return nil
	}
	manifestPath := filepath.Join(workDir, buildscript.ManifestFileName)
	findings := make([]doctorFinding, len(issues))
	for i, iss := range issues {
		findings[i] = newDoctorFinding("error", iss.Category, manifestPath, iss.Message)
	}
	return findings
}

var removedV2Selectors = map[string]string{
	"ActiveProfile":             "ActiveProfile() was removed in VMake 2.0; branch on declared options instead of config profile names",
	"AddNamedPostLinkOutput":    "AddNamedPostLinkOutput() was removed in VMake 2.0; use Target.AddNamedOutput(name, path)",
	"AddPostLinkOutputs":        "AddPostLinkOutputs() was removed in VMake 2.0; use Target.AddOutputs(paths...)",
	"ApplyKConfigPatches":       "ApplyKConfigPatches() was removed in VMake 2.0; use KConfigEntry.SetKConfigPatches",
	"BoolStr":                   "BoolStr() was removed in VMake 2.0; use Bool(name) with standard Go if/else",
	"CMakeInstallDir":           "CMakeInstallDir() was renamed to StagingDir() in VMake 2.0",
	"Configure":                 "Configure() was removed in VMake 2.0; use ActionContext.Run or ActionContext.Cmd",
	"DepBuildDir":               "DepBuildDir() was removed in VMake 2.0; declare outputs on the producer target and consume them with Target.UseTargetOutput",
	"DepOutput":                 "DepOutput() was removed in VMake 2.0; use Target.UseTargetOutput",
	"DepPackageDir":             "DepPackageDir() was removed in VMake 2.0; use ctx.DepSourceDir or Target.UseTargetOutput",
	"DepSrcDir":                 "DepSrcDir() was removed in VMake 2.0; use ctx.DepSourceDir",
	"Exec":                      "Exec() was removed in VMake 2.0; use ActionContext.Run or ActionContext.Cmd",
	"Generate":                  "BuildContext.Generate() was removed in VMake 2.0; use ctx.WriteBuildFile, ctx.GenerateFile, or TargetVoid.SetBuildFunc",
	"GetOptions":                "ConfigContext.GetOptions() was removed in VMake 2.0; use ctx.LookupOption(name)",
	"GetPatches":                "Package.GetPatches() was renamed to Package.Patches() in VMake 2.0",
	"If":                        "If() was removed in VMake 2.0; use Bool(name) with standard Go if",
	"ImportConfig":              "ImportConfig() was removed in VMake 2.0; pass imported packages directly to ctx.GenerateConfigDefines(pkgs...) or ctx.GenerateConfigHeader(pkgs...)",
	"NewKConfigTree":            "NewKConfigTree() was removed from pkg/api in VMake 2.0; use built-in Kconfig entries via ConfigContext.KConfig",
	"OnEval":                    "KConfigEntry.OnEval() was removed in VMake 2.0; use built-in Kconfig evaluation",
	"OnInstall":                 "OnInstall() was removed in VMake 2.0; declare staging items with ctx.AddInstalls or target SetInstall in OnBuild",
	"OnLoad":                    "KConfigEntry.OnLoad() was removed in VMake 2.0; use built-in Kconfig loading",
	"OnPackage":                 "OnPackage() was removed in VMake 2.0; declare package metadata and SetGit directly in Main(p)",
	"OnRender":                  "KConfigEntry.OnRender() was removed in VMake 2.0; use KConfigEntry.OnRenderText or built-in rendering",
	"RequireUnitIf":             "RequireUnitIf() was removed in VMake 2.0; use ctx.When(cond, func(ctx *api.ConfigContext) { ctx.RequireUnit(...) })",
	"RunEnv":                    "RunEnv() was removed in VMake 2.0; use Cmd(name, args...).Env(env).Run()",
	"RunEnvOutput":              "RunEnvOutput() was removed in VMake 2.0; use Cmd(name, args...).Env(env).Output()",
	"RunIn":                     "RunIn() was removed in VMake 2.0; use Cmd(name, args...).Dir(dir).Run()",
	"RunOutput":                 "RunOutput() was removed in VMake 2.0; use Cmd(name, args...).Output()",
	"Select":                    "Select() was removed in VMake 2.0; use String(name) with standard Go switch",
	"SelectPreset":              "KConfigEntry.SelectPreset() was removed in VMake 2.0; use KConfigEntry.SetDefaultPreset",
	"SetCMakeInstallDir":        "SetCMakeInstallDir() was renamed to SetStagingDir() in VMake 2.0",
	"SetConfigValue":            "SetConfigValue() was removed in VMake 2.0; use Option.SetDefault or DepConfigContext.SetDefault",
	"SetOnApply":                "SetOnApply() was removed in VMake 2.0; use ctx.When(cond, func(ctx *api.ConfigContext) { ... }) in OnConfig",
	"SetProvidedLinkerScript":   "SetProvidedLinkerScript() was removed in VMake 2.0; publish the linker script with Target.AddNamedOutput and consume it with Target.UseTargetOutput",
	"SetTree":                   "KConfigEntry.SetTree() was removed in VMake 2.0; use built-in Kconfig files via KConfigEntry.SetRoot/SetSrcDir",
	"SyncConfigDefines":         "SyncConfigDefines() was removed in VMake 2.0; use ctx.GenerateConfigDefines(pkgs...)",
	"TargetMetaBool":            "TargetMetaBool() was removed in VMake 2.0; use ctx.TargetMeta(ref, key)",
	"TargetMetaInt":             "TargetMetaInt() was removed in VMake 2.0; use ctx.TargetMeta(ref, key)",
	"TargetMetaString":          "TargetMetaString() was removed in VMake 2.0; use ctx.TargetMeta(ref, key)",
	"TargetOutput":              "BuildContext.TargetOutput() was removed in VMake 2.0; use Target.UseTargetOutput",
	"Toolchain":                 "Toolchain() was replaced by ToolchainName() in VMake 2.0",
	"TryRun":                    "context TryRun(name, args...) was removed in VMake 2.0; use Cmd(name, args...).TryRun()",
	"TryRunOutput":              "TryRunOutput() was removed in VMake 2.0; use Cmd(name, args...).TryOutput()",
	"UseDepLinkerScript":        "UseDepLinkerScript() was removed in VMake 2.0; use Target.UseTargetOutput",
	"UseDependencyLinkerScript": "UseDependencyLinkerScript() was removed in VMake 2.0; use Target.UseTargetOutput",
	"WhenAny":                   "WhenAny() was removed in VMake 2.0; use Matches(api.In(...)) or standard Go switch",
	"WhenNot":                   "WhenNot() was removed in VMake 2.0; use !Bool(name) or Matches(api.Ne(...))",
}

var removedV2APISymbols = map[string]string{
	"ConfigAccessor":    "api.ConfigAccessor was removed in VMake 2.0; use a minimal Go interface with Bool/String/Int/Matches",
	"DepOptionDefault":  "api.DepOptionDefault is not exposed to scripts in VMake 2.0; DepConfigContext.SetDefault updates same-phase reads directly",
	"GroupGlobal":       "api.GroupGlobal was removed in VMake 2.0; use ConfigContext.GlobalOption(name)",
	"InstallContext":    "api.InstallContext was removed in VMake 2.0; use BuildContext.AddInstalls in OnBuild",
	"InstallFunc":       "api.InstallFunc was removed in VMake 2.0; use BuildContext.AddInstalls in OnBuild",
	"InstallItemHolder": "api.InstallItemHolder was removed in VMake 2.0",
	"InstalledPackage":  "api.InstalledPackage was removed in VMake 2.0",
	"KConfigKind":       "api.KConfigKind was removed from pkg/api in VMake 2.0",
	"KConfigNode":       "api.KConfigNode was removed from pkg/api in VMake 2.0",
	"KConfigTree":       "api.KConfigTree was removed from pkg/api in VMake 2.0",
	"KConfigType":       "api.KConfigType was removed from pkg/api in VMake 2.0",
	"NewConfigAccessor": "api.NewConfigAccessor is not exposed to scripts in VMake 2.0",
	"PackageFunc":       "api.PackageFunc was removed in VMake 2.0; use api.ActionFunc (func(act *api.ActionContext) error) for SetBuildFunc",
	"SourceLocal":       "api.SourceLocal was removed in VMake 2.0",
	"SourceOrigin":      "api.SourceOrigin was removed in VMake 2.0",
	"SourceRemote":      "api.SourceRemote was removed in VMake 2.0",
}

func checkSourceV2Migration(src buildscript.Source) []doctorFinding {
	if src.Dir != "" {
		return checkDirV2Migration(src.Dir)
	}
	if src.Path != "" {
		return checkFileV2Migration(src.Path)
	}
	return nil
}

func checkScriptExportsV2Migration(workDir string, manifest *buildscript.Manifest) []doctorFinding {
	if manifest == nil || manifest.Script == nil || len(manifest.Script.Exports) == 0 {
		return nil
	}
	baseRoot := workDir
	if root := strings.TrimSpace(manifest.Script.Root); root != "" && root != "." {
		baseRoot = filepath.Join(workDir, filepath.FromSlash(root))
	}
	seenDirs := make(map[string]bool)
	var findings []doctorFinding
	for _, rawExp := range manifest.Script.Exports {
		exp := strings.TrimSpace(rawExp)
		if exp == "" {
			continue
		}
		dir := baseRoot
		if exp != "." {
			dir = filepath.Join(baseRoot, filepath.FromSlash(exp))
		}
		dir = filepath.Clean(dir)
		if seenDirs[dir] {
			continue
		}
		seenDirs[dir] = true
		findings = append(findings, checkDirV2Migration(dir)...)
	}
	return findings
}

func checkDirV2Migration(dir string) []doctorFinding {
	files, err := gosrc.ListGoFiles(dir)
	if err != nil || len(files) == 0 {
		return nil
	}
	var findings []doctorFinding
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		findings = append(findings, checkFileV2Migration(file)...)
	}
	return findings
}

func checkFileV2Migration(file string) []doctorFinding {
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, file, nil, 0)
	if err != nil || parsed == nil {
		return nil
	}
	var seen []string
	var findings []doctorFinding
	emit := func(key, msg string) {
		if slices.Contains(seen, key) {
			return
		}
		seen = append(seen, key)
		findings = append(findings, newDoctorFinding("error", "v2Migration", file, msg))
	}
	apiAliases := make(map[string]bool)
	importedPkgs := make(map[string]bool)
	for _, imp := range parsed.Imports {
		pathVal, uerr := strconv.Unquote(imp.Path.Value)
		if uerr != nil {
			continue
		}
		localName := filepath.Base(pathVal)
		if imp.Name != nil && imp.Name.Name != "" {
			localName = imp.Name.Name
		}
		if localName != "_" && localName != "." {
			importedPkgs[localName] = true
		}
		switch pathVal {
		case "github.com/spock2300/vmake/pkg/toolchain":
			emit("import:pkg/toolchain", `import "github.com/spock2300/vmake/pkg/toolchain" was removed from build scripts in VMake 2.0; use ctx.ToolchainName(), act.CC(), or act.ToolPrefix()`)
		case "github.com/spock2300/vmake/pkg/api":
			if localName != "_" && localName != "." {
				apiAliases[localName] = true
			}
		}
	}
	ast.Inspect(parsed, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.SelectorExpr:
			if node.Sel == nil {
				return true
			}
			if pkgIdent, ok := node.X.(*ast.Ident); ok && apiAliases[pkgIdent.Name] {
				name := node.Sel.Name
				if msg, bad := removedV2APISymbols[name]; bad {
					emit("api:"+name, msg)
				} else if strings.HasPrefix(name, "Bind") {
					emit("api:"+name, fmt.Sprintf("api.%s is a host-only VMake binding and is not exposed to Yaegi build scripts", name))
				}
			}
		case *ast.CallExpr:
			sel, ok := node.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel == nil {
				return true
			}
			if pkgIdent, ok := sel.X.(*ast.Ident); ok && importedPkgs[pkgIdent.Name] {
				return true
			}
			name := sel.Sel.Name
			if name == "TryRun" && len(node.Args) == 0 {
				return true
			}
			if name == "Generate" {
				if len(node.Args) != 1 {
					return true
				}
				if fn, isLit := node.Args[0].(*ast.FuncLit); isLit && (fn.Type == nil || (fn.Type.Params != nil && len(fn.Type.Params.List) != 0)) {
					return true
				}
			}
			if msg, bad := removedV2Selectors[name]; bad {
				emit("call:"+name, msg)
				return true
			}
			switch name {
			case "AddPublicIncludes":
				for _, arg := range node.Args {
					if lit, ok := arg.(*ast.BasicLit); ok && lit.Kind == token.STRING {
						if s, uerr := strconv.Unquote(lit.Value); uerr == nil && strings.HasPrefix(s, "@") {
							emit("call:AddPublicIncludes@", `@pattern header filters in AddPublicIncludes were removed in VMake 2.0; use Target.AddPublicIncludeFiles(dir, patterns...)`)
						}
					}
				}
			case "SetBuildFunc":
				if len(node.Args) == 1 {
					if fn, ok := node.Args[0].(*ast.FuncLit); ok && fn.Type != nil && fn.Type.Params != nil && len(fn.Type.Params.List) == 1 {
						if star, ok := fn.Type.Params.List[0].Type.(*ast.StarExpr); ok {
							if psel, ok := star.X.(*ast.SelectorExpr); ok && psel.Sel != nil && psel.Sel.Name == "Package" {
								emit("call:SetBuildFuncPackage", "SetBuildFunc(func(*api.Package) error) was replaced by SetBuildFunc(func(act *api.ActionContext) error) in VMake 2.0")
							}
						}
					}
				}
			case "SetGroup":
				if len(node.Args) == 1 {
					if lit, ok := node.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						if s, uerr := strconv.Unquote(lit.Value); uerr == nil && strings.EqualFold(strings.TrimSpace(s), "global") {
							emit("call:SetGroupGlobal", `Option.SetGroup("Global") was removed in VMake 2.0; use ConfigContext.GlobalOption(name)`)
						}
					}
				}
			case "When":
				if len(node.Args) >= 1 {
					if lit, ok := node.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						emit("call:WhenString", "When(option, values...) bool was removed in VMake 2.0; use Matches(api.Eq(...)) or standard Go comparison")
					}
				}
			}
		}
		return true
	})
	return findings
}
