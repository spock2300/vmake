package main

import (
	"context"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	iexec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/pkg/api"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func (app *cliApp) newCheckSymbolsCmd() *cobra.Command {
	var strict bool
	cmd := &cobra.Command{
		Use:   "check-symbols",
		Short: "Audit exported symbols of shared libraries and binaries via nm",
		Long: `Scan the built default TargetShared and TargetBinary outputs of local
packages using 'nm -D' and report issues automatically — no per-target
declaration required.

Detection categories:
  duplicate-export         Same symbol exported by multiple targets (runtime conflict risk)
  mangled-leak             C++ mangled symbol (_Z*) leaked into a C library or binary
  reserved-prefix          glibc/runtime internal symbol leaked (__libc_*, _IO_*, _Jv_*, ...)
  version-script-violation Target has SetVersionScript but exports symbols not in the .map
  no-version-script        TargetShared without version-script (info; does not fail --strict)

Requires a successful build first; scans existing build/ outputs.`,
		Run: func(cmd *cobra.Command, args []string) {
			app.runCheckSymbols(cmd.Context(), strict)
		},
	}
	cmd.Flags().BoolVar(&strict, "strict", false, "exit non-zero on any non-info finding")
	addConfigFlag(cmd)
	cmd.Flags().StringVar(&toolchainFlag, "toolchain", "", "override toolchain")
	cmd.Flags().StringArrayVarP(&ephemeralSetFlags, "set", "s", nil, "override an option for this run only (format: [@unit:][pkg:]option=value)")
	cmd.Flags().StringArrayVar(&unitFilterFlags, "unit", nil, "select build unit(s) (repeatable; includes upstream dependencies)")
	cmd.RegisterFlagCompletionFunc("toolchain", completeToolchain)
	return cmd
}

type scanArtifact struct {
	unit          string
	insp          *pipeline.Inspection
	pkgName       string
	targetName    string
	sourceDir     string
	outputPath    string
	kind          api.TargetKind
	versionScript string
	exports       []string
}

func (a scanArtifact) subject() string {
	if a.unit != "" {
		return "@" + a.unit + ":" + a.pkgName + ":" + a.targetName
	}
	return a.pkgName + ":" + a.targetName
}

type finding struct {
	category string
	severity string
	subject  string
	symbol   string
	detail   string
}

func (app *cliApp) runCheckSymbols(execution context.Context, strict bool) {
	root, err := resolveProjectRoot()
	if err != nil {
		fatalResolveRoot(err)
	}
	session, err := app.openInspection(inspectionRequest{project: projectOptions{execution: execution, root: root}, quiet: true, execQuiet: true, facts: true})
	if err != nil {
		var inspectErr *inspectionStageError
		if errors.As(err, &inspectErr) {
			vlog.Error("inspect: %v", inspectErr.err)
			exitWithCode(1)
		}
		fatalErr(err)
	}
	defer session.Close()

	sources, err := app.checkSymbolSources(session)
	if err != nil {
		fatalErr(err)
	}

	artifactCount := 0
	var findings []finding
	for _, src := range sources {
		artifacts := discoverArtifacts(src.inspection, src.unit)
		artifactCount += len(artifacts)
		findings = append(findings, scanSymbolArtifacts(artifacts)...)
	}
	if artifactCount == 0 {
		app.println("No built Shared/Binary targets found. Run 'vmake build' first.")
		return
	}

	app.reportFindings(findings, artifactCount)

	if strict && hasStrictFindings(findings) {
		exitWithCode(1)
	}
}

type symbolSource struct {
	unit       string
	inspection *pipeline.Inspection
}

func (app *cliApp) checkSymbolSources(session *inspectionSession) ([]symbolSource, error) {
	units := app.currentCommandSession().units
	isMulti := session.ctx.ResolvedConfig != nil && session.ctx.ResolvedConfig.MultiUnit
	if !isMulti && len(units) > 0 {
		return nil, errors.New("--unit is only valid for multi-unit configurations")
	}
	if !isMulti {
		attachInspectionGraphOptions(session.ctx, session.inspection, pipeline.GraphOptions{DeclareTargets: true})
		if err := declarationFailure(session.inspection); err != nil {
			return nil, err
		}
		return []symbolSource{{inspection: session.inspection}}, nil
	}
	overrides, err := app.currentBuildOverrides()
	if err != nil {
		return nil, err
	}
	mu, err := pipeline.InspectMultiUnit(session.ctx, units, overrides, pipeline.InspectOptions{FilterDeps: true, Facts: true}, true)
	if err != nil {
		return nil, err
	}
	sources := make([]symbolSource, 0, len(mu.Units))
	for _, u := range mu.Units {
		if err := declarationFailure(u.Inspection); err != nil {
			return nil, fmt.Errorf("unit %q: %w", u.Name, err)
		}
		sources = append(sources, symbolSource{unit: u.Name, inspection: u.Inspection})
	}
	return sources, nil
}

func declarationFailure(insp *pipeline.Inspection) error {
	for _, diagnostic := range insp.Diagnostics() {
		if diagnostic.Code == "VMAKE_W_TARGET_DECLARE" {
			return errors.New(diagnostic.Message)
		}
	}
	return nil
}

func scanSymbolArtifacts(artifacts []scanArtifact) []finding {
	var findings []finding
	var scanned []scanArtifact

	for i := range artifacts {
		a := &artifacts[i]
		if _, err := os.Stat(a.outputPath); err != nil {
			findings = append(findings, finding{
				category: "missing-artifact",
				severity: "error",
				subject:  a.subject(),
				detail:   fmt.Sprintf("build output not found: %s", a.outputPath),
			})
			continue
		}
		if err := checkDynamicSymbols(a.outputPath); err != nil {
			severity, category := "error", "tool-error"
			if errors.Is(err, errNoDynamicSymbols) || errors.Is(err, errNonELFArtifact) {
				severity, category = "info", "not-applicable"
			}
			findings = append(findings, finding{category: category, severity: severity, subject: a.subject(), detail: err.Error()})
			continue
		}
		view, _ := a.insp.Package(a.pkgName)
		tc := view.Toolchain
		if tc == nil {
			findings = append(findings, finding{category: "tool-error", severity: "error", subject: a.subject(), detail: "package has no resolved toolchain"})
			continue
		}
		nm, err := toolchain.ResolveToolPath(tc.Tools.NM, tc.InstallPath)
		if err != nil {
			findings = append(findings, finding{category: "tool-error", severity: "error", subject: a.subject(), detail: fmt.Sprintf("resolve nm %q: %v", tc.Tools.NM, err)})
			continue
		}
		exports, err := readExports(nm, a.outputPath)
		if err != nil {
			findings = append(findings, finding{
				category: "tool-error",
				severity: "error",
				subject:  a.subject(),
				detail:   err.Error(),
			})
			continue
		}
		a.exports = exports
		scanned = append(scanned, *a)
	}

	findings = append(findings, detectMangledLeaks(scanned)...)
	findings = append(findings, detectReservedPrefixes(scanned)...)
	findings = append(findings, detectVersionScriptViolations(scanned)...)
	findings = append(findings, detectNoVersionScript(scanned)...)
	findings = append(findings, detectDuplicateExports(scanned)...)
	return findings
}

func discoverArtifacts(inspection *pipeline.Inspection, unit string) []scanArtifact {
	var out []scanArtifact
	for _, name := range inspection.Order() {
		facts, ok := inspection.Facts(name)
		if !ok || facts.Kind != "local" {
			continue
		}
		view, ok := inspection.Package(name)
		if !ok || view.Skipped || !view.Needed || view.Toolchain == nil {
			continue
		}
		sourceDir, buildDir := "", ""
		if view.Dirs != nil {
			sourceDir, buildDir = view.Dirs.SourceDir, view.Dirs.BuildDir
		}
		for _, fact := range inspection.Targets(name) {
			target := fact.Target
			kind := target.Kind()
			if kind != api.TargetShared && kind != api.TargetBinary {
				continue
			}
			if !target.IsDefault() {
				continue
			}
			outputPath := ""
			if buildDir != "" {
				outputPath = fact.OutputPath
			}
			out = append(out, scanArtifact{
				unit:          unit,
				insp:          inspection,
				pkgName:       name,
				targetName:    target.Name(),
				sourceDir:     sourceDir,
				outputPath:    outputPath,
				kind:          kind,
				versionScript: target.VersionScript(),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].unit != out[j].unit {
			return out[i].unit < out[j].unit
		}
		if out[i].pkgName != out[j].pkgName {
			return out[i].pkgName < out[j].pkgName
		}
		return out[i].targetName < out[j].targetName
	})
	return out
}

var (
	crtSymbols = map[string]bool{
		"_init": true, "_fini": true,
		"_GLOBAL_OFFSET_TABLE_": true,
		"__bss_start":           true, "_edata": true, "_end": true,
		"_DYNAMIC": true, "_PROCEDURE_LINKAGE_TABLE_": true,
		"_Jv_RegisterClasses": true,
	}

	mangledRe = regexp.MustCompile(`^_Z`)

	reservedPrefixes = []string{
		"__libc_",
		"_IO_",
		"_Jv_",
		"_ITM_",
		"__cxa_",
		"__gxx_",
		"__gnu_",
	}
)

var errNoDynamicSymbols = errors.New("not applicable: ELF artifact has no dynamic symbol table")
var errNonELFArtifact = errors.New("not applicable: artifact is not ELF; PE/Mach-O export analysis is not supported")

func checkDynamicSymbols(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	var magic [4]byte
	if _, err := io.ReadFull(file, magic[:]); err != nil {
		return fmt.Errorf("read artifact header %s: %w", path, err)
	}
	if string(magic[:]) != elf.ELFMAG {
		return errNonELFArtifact
	}
	f, err := elf.NewFile(file)
	if err != nil {
		return err
	}
	defer f.Close()
	for _, section := range f.Sections {
		if section.Type == elf.SHT_DYNSYM && section.Size > 0 {
			return nil
		}
	}
	return errNoDynamicSymbols
}

func readExports(nm, path string) ([]string, error) {
	out, err := iexec.RunWithOptions(nm, []string{"-D", "--defined-only", path}, iexec.RunOptions{Quiet: true})
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	var syms []string
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		typ := fields[1]
		if typ == "A" || typ == "a" {
			continue
		}
		sym := fields[len(fields)-1]
		if idx := strings.Index(sym, "@"); idx >= 0 {
			sym = sym[:idx]
		}
		if sym == "" || seen[sym] {
			continue
		}
		if crtSymbols[sym] {
			continue
		}
		seen[sym] = true
		syms = append(syms, sym)
	}
	return syms, nil
}

func detectMangledLeaks(artifacts []scanArtifact) []finding {
	var findings []finding
	for i := range artifacts {
		a := &artifacts[i]
		for _, sym := range a.exports {
			if mangledRe.MatchString(sym) {
				findings = append(findings, finding{
					category: "mangled-leak",
					severity: "warn",
					subject:  a.subject(),
					symbol:   sym,
					detail:   "C++ mangled symbol detected (missing visibility=hidden or version-script?)",
				})
			}
		}
	}
	return findings
}

func detectReservedPrefixes(artifacts []scanArtifact) []finding {
	var findings []finding
	for i := range artifacts {
		a := &artifacts[i]
		for _, sym := range a.exports {
			for _, pfx := range reservedPrefixes {
				if strings.HasPrefix(sym, pfx) {
					findings = append(findings, finding{
						category: "reserved-prefix",
						severity: "warn",
						subject:  a.subject(),
						symbol:   sym,
						detail:   fmt.Sprintf("reserved/internal prefix %q (likely runtime leak)", pfx),
					})
					break
				}
			}
		}
	}
	return findings
}

func expandInspectBuildPattern(buildDir, pattern string) (string, bool) {
	slashed := filepath.ToSlash(pattern)
	if slashed == api.BindBuildDirToken() {
		if buildDir == "" {
			return "", false
		}
		return buildDir, true
	}
	prefix := api.BindBuildDirToken() + "/"
	if strings.HasPrefix(slashed, prefix) {
		if buildDir == "" {
			return "", false
		}
		return filepath.Join(buildDir, filepath.FromSlash(strings.TrimPrefix(slashed, prefix))), true
	}
	return pattern, true
}

func detectVersionScriptViolations(artifacts []scanArtifact) []finding {
	var findings []finding
	for i := range artifacts {
		a := &artifacts[i]
		if a.versionScript == "" {
			continue
		}
		scriptPath := a.versionScript
		if expanded, ok := expandInspectBuildPattern(filepath.Dir(a.outputPath), scriptPath); ok {
			scriptPath = expanded
		}
		if !filepath.IsAbs(scriptPath) {
			for _, dir := range []string{a.sourceDir, ".", filepath.Dir(a.outputPath)} {
				if dir == "" {
					continue
				}
				candidate := filepath.Join(dir, scriptPath)
				if _, err := os.Stat(candidate); err == nil {
					scriptPath = candidate
					break
				}
			}
		}
		declared, err := parseVersionScriptGlobals(scriptPath)
		if err != nil {
			findings = append(findings, finding{
				category: "version-script-violation",
				severity: "warn",
				subject:  a.subject(),
				detail:   fmt.Sprintf("could not parse %s: %v", a.versionScript, err),
			})
			continue
		}
		if declared == nil {
			continue
		}
		for _, sym := range a.exports {
			if !declared[sym] {
				findings = append(findings, finding{
					category: "version-script-violation",
					severity: "warn",
					subject:  a.subject(),
					symbol:   sym,
					detail:   fmt.Sprintf("exported but not in %s global section", a.versionScript),
				})
			}
		}
	}
	return findings
}

func detectNoVersionScript(artifacts []scanArtifact) []finding {
	var findings []finding
	for i := range artifacts {
		a := &artifacts[i]
		if a.kind == api.TargetShared && a.versionScript == "" {
			findings = append(findings, finding{
				category: "no-version-script",
				severity: "info",
				subject:  a.subject(),
				detail:   "TargetShared without version-script; consider adding one to restrict exports",
			})
		}
	}
	return findings
}

func detectDuplicateExports(artifacts []scanArtifact) []finding {
	owners := make(map[string][]string)
	for i := range artifacts {
		a := &artifacts[i]
		for _, sym := range a.exports {
			owners[sym] = append(owners[sym], a.subject())
		}
	}
	var findings []finding
	for sym, list := range owners {
		if len(list) <= 1 {
			continue
		}
		sort.Strings(list)
		findings = append(findings, finding{
			category: "duplicate-export",
			severity: "warn",
			symbol:   sym,
			detail:   strings.Join(list, ", "),
		})
	}
	return findings
}

func parseVersionScriptGlobals(path string) (map[string]bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	content := string(data)
	inGlobal := false
	result := make(map[string]bool)
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "/*") || strings.HasPrefix(line, "//") {
			continue
		}
		if strings.HasPrefix(line, "global:") || strings.Contains(line, "global:") {
			inGlobal = true
			rest := strings.SplitN(line, "global:", 2)[1]
			collectGlobalSymbols(rest, result)
			continue
		}
		if strings.HasPrefix(line, "local:") || strings.Contains(line, "local:") {
			inGlobal = false
			continue
		}
		if strings.HasPrefix(line, "};") || strings.HasPrefix(line, "}") {
			inGlobal = false
			continue
		}
		if inGlobal {
			collectGlobalSymbols(line, result)
		}
	}
	return result, nil
}

func collectGlobalSymbols(line string, result map[string]bool) {
	line = strings.TrimRight(line, ";")
	line = strings.TrimSpace(line)
	if line == "" || line == "*" {
		return
	}
	if strings.ContainsAny(line, " \t{};\"") {
		for _, tok := range strings.FieldsFunc(line, func(r rune) bool {
			return r == ' ' || r == '\t' || r == '{' || r == '}' || r == ';' || r == '"'
		}) {
			if tok != "" && tok != "*" {
				result[tok] = true
			}
		}
		return
	}
	result[line] = true
}

func hasStrictFindings(findings []finding) bool {
	for _, f := range findings {
		if f.severity == "warn" || f.severity == "error" {
			return true
		}
	}
	return false
}

func (app *cliApp) reportFindings(findings []finding, artifactCount int) {
	if len(findings) == 0 {
		app.printf("Symbol audit: OK (%d artifacts scanned, no discrepancies)\n", artifactCount)
		return
	}

	byCategory := make(map[string][]finding)
	for _, f := range findings {
		byCategory[f.category] = append(byCategory[f.category], f)
	}

	app.printf("Symbol audit: %d finding(s) across %d artifacts\n", len(findings), artifactCount)

	categoryOrder := []string{
		"not-applicable",
		"missing-artifact",
		"tool-error",
		"duplicate-export",
		"mangled-leak",
		"reserved-prefix",
		"version-script-violation",
		"no-version-script",
	}
	for _, cat := range categoryOrder {
		items := byCategory[cat]
		if len(items) == 0 {
			continue
		}
		severity := items[0].severity
		app.printf("\n[%s] (%s, %d)\n", cat, severity, len(items))
		for _, f := range items {
			switch f.category {
			case "duplicate-export":
				app.printf("  %s exported by: %s\n", f.symbol, f.detail)
			case "no-version-script":
				app.printf("  %s: %s\n", f.subject, f.detail)
			case "missing-artifact", "tool-error":
				app.printf("  %s: %s\n", f.subject, f.detail)
			default:
				if f.symbol != "" {
					app.printf("  %s: %s — %s\n", f.subject, f.symbol, f.detail)
				} else {
					app.printf("  %s: %s\n", f.subject, f.detail)
				}
			}
		}
	}
}
