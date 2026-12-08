package main

import (
	"fmt"
	"os"
	"path/filepath"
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
	"github.com/spock2300/vmake/pkg/toolchain"
	"github.com/spock2300/vmake/pkg/version"
)

func (app *cliApp) newDoctorCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Diagnose host capabilities and build.go patterns",
		Long: `Reports optional symbolic-link support, the Git for Windows userland, make,
and the selected C toolchain. Scans build.go files in the current project for patterns that currently work
but may become errors in future vmake versions:

  - [autoWire] Package uses OnRequire/AddRequires but its targets don't call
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
	addConfigFlag(cmd)
	cmd.Flags().StringVar(&toolchainFlag, "toolchain", "", "toolchain to diagnose (default: active config, chip PreferredToolchain, or host)")
	cmd.RegisterFlagCompletionFunc("toolchain", completeToolchain)
	return cmd
}

type doctorFinding struct {
	Severity string `json:"severity"`
	Category string `json:"category"`
	File     string `json:"file"`
	Message  string `json:"message"`
}

func (app *cliApp) runDoctor() {
	startDir, err := os.Getwd()
	if err != nil {
		fatalMsg("getwd: %v", err)
	}

	workDir := startDir
	if projectDir := findProjectDirSoft(); projectDir != "" {
		workDir = projectDir
	}
	cfg, cfgPath, err := config.LoadProjectWithOverride(workDir, configFlag)
	if err != nil {
		fatalMsg("load project config: %v", err)
	}
	resolvedCfg, resErr := config.ResolveProjectConfig(workDir, cfgPath, cfg)
	if resErr == nil && !resolvedCfg.MultiUnit && len(resolvedCfg.Units) == 1 {
		cfg = resolvedCfg.Units[0].Config
	}
	nested := checkNestedProjectMarker(startDir, workDir)
	entries, err := pipeline.ScanPackages(workDir)
	if err != nil {
		fatalMsg("scan: %v", err)
	}
	sources := make([]buildscript.Source, 0, len(entries))
	for _, entry := range entries {
		sources = append(sources, *buildscript.NewSource(entry.Name, filepath.Join(entry.Dir, "build.go"), entry.Dir, api.SourceLocal))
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
		if target.Err != nil {
			msg := target.Err.Error()
			if len(target.Units) > 0 {
				msg = fmt.Sprintf("unit %s: %s", strings.Join(target.Units, ", "), msg)
			}
			findings = append(findings, doctorFinding{Severity: "error", Category: "config", Message: msg})
			continue
		}
		if target.Conflict != "" {
			msg := target.Conflict
			if len(target.Units) > 0 {
				msg = fmt.Sprintf("unit %s: %s", strings.Join(target.Units, ", "), target.Conflict)
			}
			findings = append(findings, doctorFinding{Severity: "error", Category: "toolchain", Message: msg})
			continue
		}
		tc, tcErr := toolchain.GetManager().GetToolchain(target.Name)
		if tcErr != nil {
			findings = append(findings, doctorFinding{Severity: "error", Category: "toolchain", Message: tcErr.Error() + unitSuffix})
			continue
		}
		findings = append(findings, checkToolchain(tc, unitSuffix, checkedMake)...)
	}
	findings = append(findings, checkInstalledSkill(getSkillPath())...)
	findings = append(findings, nested...)
	findings = append(findings, checkDoctorProjectConfigs(workDir)...)

	manifest, _, manifestErr := buildscript.LoadManifest(workDir)
	if manifestErr != nil {
		findings = append(findings, doctorFinding{
			Severity: "error",
			File:     filepath.Join(workDir, buildscript.ManifestFileName),
			Category: "manifest",
			Message:  manifestErr.Error(),
		})
	} else if manifest != nil {
		findings = append(findings, checkManifestScriptExports(workDir, manifest)...)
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
			findings = append(findings, doctorFinding{
				Severity: "error",
				File:     src.Path,
				Category: "deprecated",
				Message:  `SetRoot() was removed in VMake 2.0; declare "roots" in vmake.json instead`,
			})
		}
	}

	explicitRoots := manifest != nil && (len(manifest.Roots) > 0 || len(manifest.DevRoots) > 0)
	cfgRoots := cfg != nil && (cfg.Root != "" || len(cfg.Roots) > 0 || cfg.IsMultiUnit())
	if !explicitRoots && !cfgRoots && !hasRootBuildGo && len(sources) > 1 {
		findings = append(findings, doctorFinding{
			Severity: "warn",
			Category: "noRoot",
			Message:  `multi-package workspace has no "roots" in vmake.json and no root build.go; declare "roots" in vmake.json to make entry points explicit`,
		})
	}

	reportDoctorFindings(workDir, findings)
}

func checkDoctorProjectConfigs(workDir string) []doctorFinding {
	infos := config.ValidateProjectConfigFiles(workDir)
	var findings []doctorFinding
	for _, info := range infos {
		if info.Error != nil {
			file := info.Path
			if file == "" {
				file = filepath.Join(workDir, filepath.FromSlash(info.Name))
			}
			findings = append(findings, doctorFinding{
				Severity: "error",
				File:     file,
				Category: "config",
				Message:  info.Error.Error(),
			})
		}
	}
	return findings
}

func checkNestedProjectMarker(startDir, workDir string) []doctorFinding {
	if projectOverride != "" || !hasProjectConfig(workDir) {
		return nil
	}
	enclosing, ok := findEnclosingProjectRoot(workDir)
	if !ok || filepath.Clean(enclosing) == filepath.Clean(workDir) {
		return nil
	}
	marker := filepath.Join(workDir, ".vmake")
	return []doctorFinding{{
		Severity: "warn",
		File:     marker,
		Category: "nestedProjectMarker",
		Message:  fmt.Sprintf("current directory %s has its own .vmake marker, so vmake selected it as the project root instead of the enclosing project root %s; run vmake -C %s ... or remove %s; this nested marker shadows the project root", workDir, enclosing, enclosing, marker),
	}}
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
	m, err := readSkillManifest(dir)
	if err != nil {
		message := "installed vmake skill has no version record; run vmake skill install"
		if !os.IsNotExist(err) {
			message = fmt.Sprintf("cannot read the installed vmake skill version: %v; run vmake skill install", err)
		}
		return []doctorFinding{{Severity: "error", Category: "skill", File: dir, Message: message}}
	}
	if m.SchemaVersion != 1 || m.SkillDigest == "" {
		return []doctorFinding{{
			Severity: "error",
			Category: "skill",
			File:     dir,
			Message:  "installed vmake skill has an invalid version record; run vmake skill install",
		}}
	}
	digest, err := embeddedSkillDigest()
	if err != nil {
		return []doctorFinding{{
			Severity: "error",
			Category: "skill",
			File:     dir,
			Message:  fmt.Sprintf("cannot compute the embedded skill digest: %v", err),
		}}
	}
	if m.SkillDigest != digest {
		message := fmt.Sprintf("installed vmake skill does not match this vmake binary (installed by %s %s, running %s %s); run vmake skill install",
			m.Version, m.Commit, version.Version, version.GitCommit)
		if m.Version == version.Version && m.Commit == version.GitCommit {
			message = "installed vmake skill content does not match this vmake binary; run vmake skill install"
		}
		return []doctorFinding{{
			Severity: "error",
			Category: "skill",
			File:     dir,
			Message:  message,
		}}
	}
	return []doctorFinding{{
		Severity: "ok",
		Category: "skill",
		Message:  "installed vmake skill matches " + version.Version,
	}}
}

func checkAutoWire(src buildscript.Source) []doctorFinding {
	if !packageSourceContains(src, "AddRequires") {
		return nil
	}
	if packageSourceContains(src, "AddDeps") || packageSourceContains(src, "UseRequires") {
		return nil
	}

	return []doctorFinding{{
		Severity: "warn",
		File:     src.Path,
		Category: "autoWire",
		Message:  "package uses AddRequires but targets have no AddDeps or UseRequires; AddRequires does not create target build edges",
	}}
}

func (app *cliApp) resolveDoctorToolchains(workDir string, cfg *config.ConfigFile, resolvedCfg *config.ResolvedProjectConfig, nested []doctorFinding, sources []buildscript.Source) []pipeline.DoctorToolchainTarget {
	if toolchainFlag != "" {
		return []pipeline.DoctorToolchainTarget{{Name: toolchainFlag}}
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
	return pipeline.ResolveDoctorToolchainsFromConfig(resolvedCfg, cfg)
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

func packageSourceContains(src buildscript.Source, needle string) bool {
	if src.Dir != "" {
		files, err := gosrc.ListGoFiles(src.Dir)
		if err == nil {
			for _, file := range files {
				if fileContains(file, needle) {
					return true
				}
			}
			return false
		}
	}
	return fileContains(src.Path, needle)
}

func fileContains(path, needle string) bool {
	data, err := os.ReadFile(path)
	return err == nil && strings.Contains(string(data), needle)
}

func hasSetRoot(src buildscript.Source) bool {
	return packageSourceContains(src, "SetRoot(")
}

func checkManifestScriptExports(workDir string, manifest *buildscript.Manifest) []doctorFinding {
	if manifest == nil || manifest.Script == nil || len(manifest.Script.Exports) == 0 {
		return nil
	}
	manifestPath := filepath.Join(workDir, buildscript.ManifestFileName)
	scriptRoot := strings.TrimSpace(manifest.Script.Root)
	if scriptRoot == "" {
		scriptRoot = "."
	}
	if filepath.IsAbs(scriptRoot) {
		return []doctorFinding{{
			Severity: "error",
			File:     manifestPath,
			Category: "manifest",
			Message:  fmt.Sprintf("script.root must be relative, got %q", manifest.Script.Root),
		}}
	}
	rootDir := filepath.Clean(filepath.Join(workDir, filepath.FromSlash(scriptRoot)))
	relToWork, relErr := filepath.Rel(filepath.Clean(workDir), rootDir)
	if relErr != nil || relToWork == ".." || strings.HasPrefix(relToWork, ".."+string(filepath.Separator)) {
		return []doctorFinding{{
			Severity: "error",
			File:     manifestPath,
			Category: "manifest",
			Message:  fmt.Sprintf("script.root %q escapes project root", manifest.Script.Root),
		}}
	}
	var findings []doctorFinding
	for _, exp := range manifest.Script.Exports {
		expDir := rootDir
		if exp != "." {
			expDir = filepath.Join(rootDir, filepath.FromSlash(exp))
		}
		info, err := os.Stat(expDir)
		if err != nil {
			findings = append(findings, doctorFinding{
				Severity: "error",
				File:     manifestPath,
				Category: "scriptExports",
				Message:  fmt.Sprintf("script.exports entry %q: directory %s does not exist", exp, expDir),
			})
			continue
		}
		if !info.IsDir() {
			findings = append(findings, doctorFinding{
				Severity: "error",
				File:     manifestPath,
				Category: "scriptExports",
				Message:  fmt.Sprintf("script.exports entry %q: %s is not a directory", exp, expDir),
			})
			continue
		}
		entries, err := os.ReadDir(expDir)
		if err != nil {
			findings = append(findings, doctorFinding{
				Severity: "error",
				File:     manifestPath,
				Category: "scriptExports",
				Message:  fmt.Sprintf("script.exports entry %q: read directory %s: %v", exp, expDir, err),
			})
			continue
		}
		hasNonTestGo := false
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
				hasNonTestGo = true
				break
			}
		}
		if !hasNonTestGo {
			findings = append(findings, doctorFinding{
				Severity: "error",
				File:     manifestPath,
				Category: "scriptExports",
				Message:  fmt.Sprintf("script.exports entry %q: directory %s contains no non-_test.go .go files", exp, expDir),
			})
		}
	}
	return findings
}
