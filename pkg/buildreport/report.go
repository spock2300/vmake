package buildreport

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spock2300/vmake/internal/jsonio"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/version"
)

const (
	CommandBuild   = "build"
	CommandRebuild = "rebuild"
	CommandTest    = "test"

	BuildReportFile = "vmake-build.json"
	TestReportFile  = "vmake-test.json"
)

type Artifact struct {
	Unit        string `json:"unit,omitempty"`
	Package     string `json:"package"`
	Target      string `json:"target"`
	BuildPath   string `json:"buildPath"`
	InstallPath string `json:"installPath"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
}

type ScriptCallbackTiming struct {
	Phase      string `json:"phase"`
	Unit       string `json:"unit,omitempty"`
	Package    string `json:"package"`
	DurationMs int64  `json:"durationMs"`
}

type ScriptTimings struct {
	PackagesLoaded    int                    `json:"packagesLoaded"`
	ResolveMs         int64                  `json:"resolveMs"`
	ImportCheckMs     int64                  `json:"importCheckMs"`
	DigestMs          int64                  `json:"digestMs"`
	CompileMs         int64                  `json:"compileMs"`
	MainMs            int64                  `json:"mainMs"`
	OnConfigMs        int64                  `json:"onConfigMs"`
	OnConfigureDepsMs int64                  `json:"onConfigureDepsMs"`
	OnBuildMs         int64                  `json:"onBuildMs"`
	Slowest           []ScriptCallbackTiming `json:"slowest,omitempty"`
}

func cloneScriptTimings(st *ScriptTimings) *ScriptTimings {
	if st == nil {
		return nil
	}
	cp := *st
	cp.Slowest = slices.Clone(st.Slowest)
	return &cp
}

type Summary struct {
	DurationMs         int64    `json:"durationMs"`
	TargetsTotal       int      `json:"targetsTotal"`
	TargetsBuilt       int      `json:"targetsBuilt"`
	TargetsUpToDate    int      `json:"targetsUpToDate"`
	TargetsSkipped     int      `json:"targetsSkipped,omitempty"`
	TargetsFailed      int      `json:"targetsFailed"`
	TestsFound         int      `json:"testsFound"`
	TestsPassed        int      `json:"testsPassed"`
	TestsFailed        int      `json:"testsFailed"`
	FilesCompiled      int      `json:"filesCompiled"`
	FilesLinked        int      `json:"filesLinked"`
	ActivitiesUpToDate int      `json:"actionsUpToDate"`
	ArtifactsInstalled int      `json:"artifactsInstalled"`
	ChangedFiles       []string `json:"changedFiles"`
	Callbacks          int      `json:"callbacks"`
	ExternalStages     int      `json:"externalStages"`
	NoOp               bool     `json:"noOp"`
}

type TestResult struct {
	Unit       string `json:"unit,omitempty"`
	Name       string `json:"name"`
	Package    string `json:"package"`
	Target     string `json:"target"`
	Passed     bool   `json:"passed"`
	NotRun     bool   `json:"notRun,omitempty"`
	SkipReason string `json:"skipReason,omitempty"`
	ElapsedMs  int64  `json:"elapsedMs"`
	ExitCode   int    `json:"exitCode"`
	Signal     string `json:"signal,omitempty"`
	Output     string `json:"output,omitempty"`
}

type UnitReport struct {
	Name         string                    `json:"name"`
	Install      bool                      `json:"install"`
	Roots        []string                  `json:"roots,omitempty"`
	DependsOn    []string                  `json:"dependsOn,omitempty"`
	Toolchain    string                    `json:"toolchain"`
	Optimization string                    `json:"optimization"`
	DebugInfo    bool                      `json:"debugInfo"`
	Assertions   bool                      `json:"assertions"`
	Global       map[string]any            `json:"global,omitempty"`
	Packages     map[string]map[string]any `json:"packages,omitempty"`
	Targets      []build.TargetResult      `json:"targets"`
}

var finishMu sync.Mutex

type Report struct {
	result          error
	Completed       bool `json:"-"`
	location        string
	configSelector  string
	SchemaVersion   int                       `json:"schemaVersion"`
	BuildID         string                    `json:"buildId"`
	Root            string                    `json:"root"`
	Status          string                    `json:"status"`
	Command         string                    `json:"command,omitempty"`
	VMakeVersion    string                    `json:"vmakeVersion,omitempty"`
	VMakeCommit     string                    `json:"vmakeCommit,omitempty"`
	Started         string                    `json:"started"`
	Finished        string                    `json:"finished"`
	DurationMs      int64                     `json:"durationMs"`
	Error           string                    `json:"error"`
	Diagnostics     []Diagnostic              `json:"diagnostics"`
	Summary         *Summary                  `json:"summary,omitempty"`
	ScriptTimings   *ScriptTimings            `json:"scriptTimings,omitempty"`
	ConfigFile      string                    `json:"configFile"`
	ConfigSHA256    string                    `json:"configSha256"`
	Global          map[string]any            `json:"global,omitempty"`
	Packages        map[string]map[string]any `json:"packages,omitempty"`
	Toolchain       string                    `json:"toolchain,omitempty"`
	Optimization    string                    `json:"optimization,omitempty"`
	DebugInfo       bool                      `json:"debugInfo,omitempty"`
	Assertions      bool                      `json:"assertions,omitempty"`
	Units           []UnitReport              `json:"units,omitempty"`
	CompileDatabase string                    `json:"compileDatabase"`
	Targets         []build.TargetResult      `json:"targets"`
	Tests           []TestResult              `json:"tests"`
	Artifacts       []Artifact                `json:"artifacts"`
}

type SummaryError struct {
	Summary string
	Err     error
}

func (e *SummaryError) Error() string { return e.Summary }

func (e *SummaryError) Unwrap() error { return e.Err }

func ReportPath(root string) string { return filepath.Join(root, "build", BuildReportFile) }

func TestReportPath(root string) string { return filepath.Join(root, "build", TestReportFile) }

func ReportPathFor(root, command string) string {
	if command == CommandTest {
		return TestReportPath(root)
	}
	return ReportPath(root)
}

func (r *Report) ReportPath() string {
	if r.location != "" {
		return r.location
	}
	return ReportPathFor(r.Root, r.Command)
}

func (r *Report) SetLocation(loc string) {
	r.location = loc
}

func (r *Report) SetConfigSelector(selector string) {
	r.configSelector = selector
}

func Begin(root, command, configSelector string) (*Report, error) {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	r := &Report{
		SchemaVersion:  2,
		BuildID:        hex.EncodeToString(id),
		Root:           root,
		Status:         "running",
		Command:        command,
		VMakeVersion:   version.Version,
		VMakeCommit:    version.GitCommit,
		Started:        time.Now().UTC().Format(time.RFC3339Nano),
		Targets:        []build.TargetResult{},
		Tests:          []TestResult{},
		Artifacts:      []Artifact{},
		Diagnostics:    []Diagnostic{},
		Global:         map[string]any{},
		Packages:       map[string]map[string]any{},
		location:       ReportPathFor(root, command),
		configSelector: configSelector,
	}
	// Persistence is deferred to Bind/Finish so visibility preflight rejections
	// can return before build/ or its report file is created; configuration
	// facts may be staged in memory first for timeout/interrupt finalization.
	return r, nil
}

func (r *Report) Finish(result *error) {
	interrupted := recover()
	if interrupted != nil {
		defer func() { panic(interrupted) }()
		*result = fmt.Errorf("build panicked: %v", interrupted)
	}
	finishMu.Lock()
	defer finishMu.Unlock()
	if r.Finished != "" {
		*result = r.result
		return
	}
	if *result == nil && !r.Completed {
		*result = fmt.Errorf("build interrupted before results were collected")
	}
	r.Finished = time.Now().UTC().Format(time.RFC3339Nano)
	r.DurationMs = ReportDuration(r.Started, r.Finished)
	diagnostics, summary := FailureDetails(*result)
	if *result != nil && r.Command == CommandTest && !errors.Is(*result, context.Canceled) && !hasErrorDiagnostic(diagnostics) {
		diagnostics = append(diagnostics, Diagnostic{Severity: "error", Code: "VMAKE_E_TEST", Message: summary})
	}
	r.Diagnostics, r.Error = diagnostics, summary
	r.Status = "succeeded"
	if *result != nil {
		if errors.Is(*result, context.Canceled) {
			r.Status = "cancelled"
		} else {
			r.Status = "failed"
		}
		r.Artifacts = []Artifact{}
	}
	if r.Summary != nil {
		r.Summary.DurationMs = r.DurationMs
		if r.Status == "failed" {
			r.Summary.NoOp = false
		}
	}
	if r.Tests == nil {
		r.Tests = []TestResult{}
	}
	r.setCompileDatabase()
	r.result = errors.Join(*result, jsonio.Save(r.ReportPath(), r))
	*result = r.result
}

func hasErrorDiagnostic(diagnostics []Diagnostic) bool {
	return slices.ContainsFunc(diagnostics, func(d Diagnostic) bool { return d.Severity == "error" })
}

func (r *Report) setCompileDatabase() {
	path := filepath.Join(r.Root, "build", "compile_commands.json")
	if _, err := os.Stat(path); err == nil {
		r.CompileDatabase = path
	}
}

func ReportDuration(started, finished string) int64 {
	start, err := time.Parse(time.RFC3339Nano, started)
	if err != nil {
		return 0
	}
	end, err := time.Parse(time.RFC3339Nano, finished)
	if err != nil {
		return 0
	}
	duration := end.Sub(start)
	if duration <= 0 {
		return 0
	}
	return duration.Milliseconds()
}

func FileDigest(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

func reportConfigFile(root, configPath string) string {
	if rel, err := filepath.Rel(root, configPath); err == nil {
		return filepath.ToSlash(rel)
	}
	return filepath.Base(configPath)
}

type TestFacts struct {
	Unit        string
	FullName    string
	PackageName string
	TargetName  string
	Passed      bool
	NotRun      bool
	SkipReason  string
	ElapsedMs   int64
	ExitCode    int
	Signal      string
	Output      string
}

type UnitFacts struct {
	Name      string
	Install   bool
	Roots     []string
	DependsOn []string
	Toolchain string
	Axes      api.BuildAxes
	Global    map[string]any
	Packages  map[string]map[string]any
	Targets   []build.TargetResult
}

// Facts is everything a report renders: the command layer projects the build
// result and runtime context into it, so rendering never imports the orchestrator.
type Facts struct {
	ConfigPath     string
	ConfigDigest   string
	Toolchain      string
	Global         map[string]any
	Axes           api.BuildAxes
	Packages       map[string]map[string]any
	MultiUnit      bool
	Units          []UnitFacts
	Targets        []build.TargetResult
	Stats          build.StatsSnapshot
	ExternalStages int
	InstallFiles   []build.InstalledFile
	ScriptTimings  *ScriptTimings
}

func (r *Report) applyConfigFacts(facts Facts) {
	r.ConfigFile, r.ConfigSHA256 = reportConfigFile(r.Root, facts.ConfigPath), facts.ConfigDigest
	r.Toolchain = facts.Toolchain
	r.Global = facts.Global
	r.setBuildAxes(api.ResolveBuildAxes(r.Global))
	if facts.ScriptTimings != nil {
		r.ScriptTimings = cloneScriptTimings(facts.ScriptTimings)
	}
}

// Stage records resolved configuration identity in memory without persisting
// the report. Visibility preflight rejections return before Bind/Finish, so
// staged facts never create build/ or rewrite an existing report; Finish
// (including timeout/SIGINT aborts during preflight) persists them with the
// terminal status.
func (r *Report) Stage(facts Facts) {
	finishMu.Lock()
	defer finishMu.Unlock()
	if r.Finished != "" {
		return
	}
	r.applyConfigFacts(facts)
}

func (r *Report) Bind(facts Facts) error {
	finishMu.Lock()
	defer finishMu.Unlock()
	if r.Finished != "" {
		return r.result
	}
	r.applyConfigFacts(facts)
	return jsonio.Save(r.ReportPath(), r)
}

func (r *Report) setBuildAxes(axes api.BuildAxes) {
	r.Optimization, r.DebugInfo, r.Assertions = axes.Optimization, axes.DebugInfo, axes.Assertions
}

func (r *Report) Partial(facts Facts, err error) {
	finishMu.Lock()
	defer finishMu.Unlock()
	if r.Finished != "" {
		return
	}
	r.Global, r.Targets = facts.Global, facts.Targets
	r.Toolchain = facts.Toolchain
	r.setBuildAxes(facts.Axes)
	r.setCompileDatabase()
	r.Packages = maps.Clone(facts.Packages)
	if facts.ScriptTimings != nil {
		r.ScriptTimings = cloneScriptTimings(facts.ScriptTimings)
	}
	r.Summary = NewSummary(facts, 0)
	r.Summary.TargetsFailed = failedTargetCount(err)
	r.Summary.NoOp = false
}

func failedTargetCount(err error) int {
	diagnostics, _ := FailureDetails(err)
	targets := make(map[string]bool)
	for _, diagnostic := range diagnostics {
		if diagnostic.Target != "" {
			targets[diagnostic.Target] = true
		}
	}
	if len(targets) > 0 {
		return len(targets)
	}
	if _, ok := errors.AsType[*build.TargetError](err); ok {
		return 1
	}
	return 0
}

func (r *Report) SetTestResults(tests []TestFacts) {
	finishMu.Lock()
	defer finishMu.Unlock()
	if r.Finished != "" {
		return
	}
	r.Tests = make([]TestResult, len(tests))
	passed, failed := 0, 0
	for i, test := range tests {
		r.Tests[i] = TestResult{
			Unit:       test.Unit,
			Name:       test.FullName,
			Package:    test.PackageName,
			Target:     test.TargetName,
			Passed:     test.Passed,
			NotRun:     test.NotRun,
			SkipReason: test.SkipReason,
			ElapsedMs:  test.ElapsedMs,
			ExitCode:   test.ExitCode,
			Signal:     test.Signal,
			Output:     test.Output,
		}
		if test.NotRun {
			continue
		}
		if test.Passed {
			passed++
		} else {
			failed++
		}
	}
	if r.Summary != nil {
		r.Summary.TestsFound = len(tests)
		r.Summary.TestsPassed = passed
		r.Summary.TestsFailed = failed
	}
}

func (r *Report) Complete(facts Facts) error {
	finishMu.Lock()
	defer finishMu.Unlock()
	if r.Finished != "" {
		return r.result
	}
	r.ConfigFile, r.ConfigSHA256 = reportConfigFile(r.Root, facts.ConfigPath), facts.ConfigDigest
	_, path, digest, err := config.LoadProjectSnapshotWithOverride(r.Root, r.configSelector)
	if err != nil {
		return err
	}
	if path != facts.ConfigPath || digest != facts.ConfigDigest {
		return fmt.Errorf("configuration changed during build")
	}
	r.Global, r.Targets = facts.Global, facts.Targets
	r.Toolchain = facts.Toolchain
	r.setBuildAxes(facts.Axes)
	r.CompileDatabase = filepath.Join(r.Root, "build", "compile_commands.json")
	if _, err := os.Stat(r.CompileDatabase); os.IsNotExist(err) {
		r.CompileDatabase = ""
	} else if err != nil {
		return err
	}
	if facts.MultiUnit {
		r.Global, r.Packages, r.Toolchain = nil, nil, ""
		r.setBuildAxes(api.BuildAxes{})
		r.Units = make([]UnitReport, 0, len(facts.Units))
		for _, u := range facts.Units {
			r.Units = append(r.Units, UnitReport{
				Name:         u.Name,
				Install:      u.Install,
				Roots:        append([]string(nil), u.Roots...),
				DependsOn:    append([]string(nil), u.DependsOn...),
				Toolchain:    u.Toolchain,
				Optimization: u.Axes.Optimization,
				DebugInfo:    u.Axes.DebugInfo,
				Assertions:   u.Axes.Assertions,
				Global:       maps.Clone(u.Global),
				Packages:     maps.Clone(u.Packages),
				Targets:      append([]build.TargetResult(nil), u.Targets...),
			})
		}
	} else {
		r.Packages = maps.Clone(facts.Packages)
	}

	seen := map[string]bool{}
	for _, file := range facts.InstallFiles {
		source, err := filepath.Abs(file.Source)
		if err != nil {
			return err
		}
		installed, err := filepath.Abs(file.Destination)
		if err != nil {
			return err
		}
		key := source + "\x00" + installed
		if seen[key] {
			continue
		}
		hash, size, err := FileDigest(source)
		if err != nil {
			return err
		}
		installedHash, _, err := FileDigest(installed)
		if err != nil {
			return err
		}
		if installedHash != hash {
			return fmt.Errorf("installed artifact differs: %s", installed)
		}
		seen[key] = true
		r.Artifacts = append(r.Artifacts, Artifact{
			Unit:        file.Unit,
			Package:     file.Package,
			Target:      file.Target,
			BuildPath:   source,
			InstallPath: installed,
			Size:        size,
			SHA256:      hash,
		})
	}
	slices.SortFunc(r.Artifacts, func(a, b Artifact) int {
		return cmp.Or(strings.Compare(a.BuildPath, b.BuildPath), strings.Compare(a.InstallPath, b.InstallPath))
	})
	r.Summary = NewSummary(facts, len(r.Artifacts))
	if facts.ScriptTimings != nil {
		r.ScriptTimings = cloneScriptTimings(facts.ScriptTimings)
	}
	r.Completed = true
	return nil
}

func NewSummary(facts Facts, artifacts int) *Summary {
	changedFiles := facts.Stats.CompiledFiles
	if changedFiles == nil {
		changedFiles = []string{}
	}
	summary := &Summary{
		FilesCompiled:      facts.Stats.Compiled,
		FilesLinked:        facts.Stats.Linked,
		Callbacks:          facts.Stats.Callbacks,
		ActivitiesUpToDate: facts.Stats.UpToDate,
		ArtifactsInstalled: artifacts,
		ChangedFiles:       changedFiles,
		ExternalStages:     facts.ExternalStages,
	}
	for _, target := range facts.Targets {
		if target.Reused {
			continue
		}
		summary.TargetsTotal++
		switch target.Status {
		case build.TargetStatusBuilt:
			summary.TargetsBuilt++
		case build.TargetStatusUpToDate:
			summary.TargetsUpToDate++
		case build.TargetStatusSkipped:
			summary.TargetsSkipped++
		}
	}
	summary.NoOp = summary.FilesCompiled == 0 && summary.FilesLinked == 0 &&
		len(summary.ChangedFiles) == 0 && summary.ExternalStages == 0
	return summary
}

func printFailedSummary(writer io.Writer, label string, report *Report, err error) {
	fmt.Fprintf(writer, "%s failed: %s\n", label, cmp.Or(report.Error, FirstErrorLine(err)))
}

func PrintSummary(writer io.Writer, report *Report, err error) {
	if report.Command == CommandTest {
		PrintTestSummary(writer, report, err)
		return
	}
	if err != nil {
		printFailedSummary(writer, "Build", report, err)
		return
	}
	summary := report.Summary
	if summary == nil {
		fmt.Fprintf(writer, "Build succeeded (buildId=%s)\n", report.BuildID)
		return
	}
	if summary.NoOp {
		fmt.Fprintf(writer, "Build succeeded: no compilation (%d targets, %d up to date, %d callbacks, %d installed) in %s (buildId=%s)\n",
			summary.TargetsTotal, summary.TargetsUpToDate, summary.Callbacks,
			summary.ArtifactsInstalled, FormatDuration(summary.DurationMs), report.BuildID)
		return
	}
	callbacks := ""
	if summary.Callbacks > 0 {
		callbacks = fmt.Sprintf(", %d callbacks", summary.Callbacks)
	}
	external := ""
	if summary.ExternalStages > 0 {
		external = fmt.Sprintf(", %d external stages", summary.ExternalStages)
	}
	fmt.Fprintf(writer, "Build succeeded: %d targets (%d built, %d up to date)%s, %d compiled, %d linked, %d installed%s in %s (buildId=%s)\n",
		summary.TargetsTotal, summary.TargetsBuilt, summary.TargetsUpToDate, callbacks,
		summary.FilesCompiled, summary.FilesLinked, summary.ArtifactsInstalled, external,
		FormatDuration(summary.DurationMs), report.BuildID)
}

func PrintTestSummary(writer io.Writer, report *Report, err error) {
	if err != nil {
		printFailedSummary(writer, "Tests", report, err)
		return
	}
	summary := report.Summary
	if summary == nil {
		fmt.Fprintf(writer, "Tests succeeded (buildId=%s)\n", report.BuildID)
		return
	}
	if summary.TestsFound == 0 {
		fmt.Fprintf(writer, "Tests succeeded: no test targets (buildId=%s)\n", report.BuildID)
		return
	}
	if skipped := summary.TestsFound - summary.TestsPassed - summary.TestsFailed; skipped > 0 {
		fmt.Fprintf(writer, "Tests succeeded: %d/%d passed (%d skipped) in %s (buildId=%s)\n",
			summary.TestsPassed, summary.TestsFound, skipped, FormatDuration(summary.DurationMs), report.BuildID)
		return
	}
	fmt.Fprintf(writer, "Tests succeeded: %d/%d passed in %s (buildId=%s)\n",
		summary.TestsPassed, summary.TestsFound, FormatDuration(summary.DurationMs), report.BuildID)
}

func FormatDuration(durationMs int64) string {
	if durationMs < 1000 {
		return fmt.Sprintf("%dms", durationMs)
	}
	return fmt.Sprintf("%.1fs", float64(durationMs)/1000)
}

func InvalidateReports(root string) error {
	return errors.Join(removeReport(ReportPath(root)), removeReport(TestReportPath(root)))
}

func removeReport(path string) error {
	err := os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
