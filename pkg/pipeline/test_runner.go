package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	exec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	vlog "github.com/spock2300/vmake/pkg/log"
)

type TestResult struct {
	Unit        string
	FullName    string
	PackageName string
	TargetName  string
	OutputPath  string
	Passed      bool
	NotRun      bool
	SkipReason  string
	Elapsed     time.Duration
	ExitCode    int
	Signal      string
	Output      string
}

type TestRunOptions struct {
	Jobs    int
	Timeout time.Duration
}

const (
	BuildTestOutputLimit  = 4096
	BuildTestOutputMarker = "...[truncated]\n"
	TestSkipExitCode      = 77
	TestTimeoutExitCode   = 124
)

var ErrNoTestTargets = errors.New("no test targets found")

func ValidateTestExecution(platform api.Platform, hostOS string) error {
	targetOS := platform.OSOrHost()
	if targetOS == "none" || targetOS != hostOS || platform.Triple != "" {
		return fmt.Errorf("cannot run tests for project target (target_os=%s, target_triple=%q) on %s; use 'vmake build --tests' to build them without execution", targetOS, platform.Triple, hostOS)
	}
	return nil
}

func ValidateTestProject(ctx *RuntimeContext) error {
	return ValidateTestProjectForFilter(ctx, nil, nil)
}

func ValidateTestProjectForFilter(ctx *RuntimeContext, packages, targets []string) error {
	if ctx != nil && ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit {
		return nil
	}
	needed, err := ComputeNeeded(ctx)
	if err != nil {
		return err
	}
	candidates := needed.Roots
	if len(packages) > 0 || len(targets) > 0 {
		entries, parseErr := (build.TargetFilter{Packages: packages, Targets: targets}).Parse()
		if parseErr != nil {
			return parseErr
		}
		var filtered []string
		for _, entry := range entries {
			pkg := canonicalPkgRef(ctx, "@local", entry.Package)
			if needed.Set[pkg] && !slices.Contains(filtered, pkg) {
				filtered = append(filtered, pkg)
			}
		}
		if len(filtered) > 0 {
			candidates = filtered
		}
	}
	sort.Strings(candidates)
	if len(candidates) == 0 {
		platform, err := ProjectPlatform(ctx)
		if err != nil {
			return err
		}
		return ValidateTestExecution(platform, runtime.GOOS)
	}
	var firstErr error
	for _, name := range candidates {
		platform, err := PackagePlatform(ctx, name)
		if err != nil {
			return err
		}
		if err := ValidateTestExecution(platform, runtime.GOOS); err == nil {
			return nil
		} else if firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func BoundedTestOutput(output string) string {
	output = strings.TrimSpace(output)
	if len(output) <= BuildTestOutputLimit {
		return output
	}
	keep := BuildTestOutputLimit - len(BuildTestOutputMarker)
	tail := output[len(output)-keep:]
	for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	return BuildTestOutputMarker + tail
}

func TestExitCode(err error) (int, string) {
	if err == nil {
		return 0, ""
	}
	var exitErr *osexec.ExitError
	if errors.As(err, &exitErr) {
		if signal, ok := testProcessSignal(exitErr); ok {
			return -1, signal
		}
		if code := exitErr.ExitCode(); code >= 0 {
			return code, ""
		}
	}
	return 1, ""
}

type plannedTestRun struct {
	index   int
	serial  bool
	timeout time.Duration
}

func RunAllTests(ctx context.Context, result *BuildResult) ([]TestResult, error) {
	return RunAllTestsWithOptions(ctx, result, TestRunOptions{Jobs: 1})
}

func RunAllTestsWithOptions(ctx context.Context, result *BuildResult, opts TestRunOptions) ([]TestResult, error) {
	if opts.Timeout < 0 {
		return nil, fmt.Errorf("test timeout must be >= 0, got %s", opts.Timeout)
	}
	var tests []TestResult
	var planned []plannedTestRun

	collectFromGraph := func(unitName string, graph *build.BuildGraph, closure build.TargetClosure, layouts map[string]*build.PackageLayout, placements map[string]build.ArtifactPlacement) error {
		if graph == nil {
			return nil
		}
		for _, fullName := range graph.Order {
			if closure.Active != nil && !closure.Active[fullName] {
				continue
			}
			node, err := graph.GetNode(fullName)
			if err != nil {
				continue
			}
			if !node.Target.IsTest() || !node.Target.IsDefault() {
				continue
			}
			kind := node.Target.Kind()
			reason := api.BindTargetSkipReason(node.Target)
			if kind != api.TargetBinary && (kind != api.TargetVoid || reason == "") {
				continue
			}

			layout, ok := layouts[node.PkgName]
			if !ok || layout == nil {
				return fmt.Errorf("test target %s has no resolved package layout", fullName)
			}
			platform := layout.Platform
			if err := ValidateTestExecution(platform, runtime.GOOS); err != nil {
				if unitName != "" {
					return fmt.Errorf("unit %q: %w", unitName, err)
				}
				return err
			}

			if reason != "" {
				tests = append(tests, TestResult{
					Unit:        unitName,
					FullName:    fullName,
					PackageName: node.PkgName,
					TargetName:  node.Target.Name(),
					NotRun:      true,
					SkipReason:  reason,
				})
				continue
			}

			placement, ok := placements[fullName]
			if !ok || placement.OutputPath == "" {
				return fmt.Errorf("test target %s has no build placement", fullName)
			}
			outputPath := placement.OutputPath
			if _, err := os.Stat(outputPath); err != nil {
				vlog.Error("FAIL %s (binary not found: %s)", fullName, outputPath)
				return fmt.Errorf("test binary missing: %w", err)
			}

			timeout := opts.Timeout
			if timeout == 0 {
				if targetSec := api.BindTargetTestTimeout(node.Target); targetSec > 0 {
					timeout = time.Duration(targetSec) * time.Second
				}
			}

			idx := len(tests)
			tests = append(tests, TestResult{
				Unit:        unitName,
				FullName:    fullName,
				PackageName: node.PkgName,
				TargetName:  node.Target.Name(),
				OutputPath:  outputPath,
			})
			planned = append(planned, plannedTestRun{
				index:   idx,
				serial:  api.BindTargetIsTestSerial(node.Target),
				timeout: timeout,
			})
		}
		return nil
	}

	if result.MultiUnit {
		for _, u := range result.Units {
			if err := collectFromGraph(u.Name, u.Graph, u.BuildClosure, u.Layouts, u.TargetPlacements); err != nil {
				return nil, err
			}
		}
	} else {
		if err := collectFromGraph("", result.Graph, result.BuildClosure, result.Layouts, result.TargetPlacements); err != nil {
			return nil, err
		}
	}

	if len(tests) == 0 {
		return nil, ErrNoTestTargets
	}

	vlog.Info("")
	vlog.Info("Running %d test(s)...", len(tests))

	for i := range tests {
		if tests[i].NotRun && tests[i].SkipReason != "" {
			vlog.Info("")
			vlog.Info("[%s]", tests[i].FullName)
			vlog.Info("SKIP %s (%s)", tests[i].FullName, tests[i].SkipReason)
		}
	}

	workers := opts.Jobs
	if workers < 0 {
		workers = 1
	} else if workers == 0 {
		workers = runtime.NumCPU()
	}

	var parallelRuns []plannedTestRun
	var serialRuns []plannedTestRun
	for _, p := range planned {
		if p.serial {
			serialRuns = append(serialRuns, p)
		} else {
			parallelRuns = append(parallelRuns, p)
		}
	}

	var logMu sync.Mutex
	runOne := func(p plannedTestRun, concurrent bool) bool {
		if ctx.Err() != nil {
			return false
		}
		t := &tests[p.index]
		if !concurrent {
			vlog.Info("")
			vlog.Info("[%s]", t.FullName)
		}
		start := time.Now()
		output, runErr := exec.RunWithOptions(t.OutputPath, nil, exec.RunOptions{
			Dir:           filepath.Dir(t.OutputPath),
			Context:       ctx,
			Timeout:       p.timeout,
			Quiet:         concurrent,
			CaptureStderr: true,
		})
		t.Elapsed = time.Since(start)
		if ctx.Err() != nil {
			t.NotRun = true
			t.SkipReason = "interrupted"
			return false
		}

		rawOut := string(output)
		if commandErr, ok := runErr.(*exec.CommandError); ok {
			rawOut = commandErr.Output
		}
		timedOut := p.timeout > 0 && errors.Is(runErr, context.DeadlineExceeded)
		if timedOut {
			t.Passed = false
			t.ExitCode = TestTimeoutExitCode
			msg := fmt.Sprintf("timed out after %s", p.timeout)
			if strings.TrimSpace(rawOut) != "" {
				t.Output = BoundedTestOutput(rawOut + "\n" + msg)
			} else {
				t.Output = msg
			}
		} else {
			t.ExitCode, t.Signal = TestExitCode(runErr)
			t.Output = BoundedTestOutput(rawOut)
			if t.ExitCode == TestSkipExitCode && t.Signal == "" {
				t.Passed = false
				t.NotRun = true
				t.SkipReason = "skipped (exit 77)"
			} else {
				t.Passed = runErr == nil
			}
		}

		logMu.Lock()
		if concurrent {
			vlog.Info("")
			vlog.Info("[%s]", t.FullName)
			if trimmed := strings.TrimRight(rawOut, "\r\n"); strings.TrimSpace(trimmed) != "" {
				if !exec.IsQuiet() {
					vlog.Info("%s", trimmed)
				} else if !t.Passed && !t.NotRun {
					vlog.Error("%s", trimmed)
				}
			}
		}
		switch {
		case t.NotRun && t.SkipReason == "skipped (exit 77)":
			vlog.Info("SKIP %s (%s)", t.FullName, t.Elapsed.Round(time.Millisecond))
		case timedOut:
			vlog.Error("FAIL %s (timed out after %s)", t.FullName, p.timeout)
		case t.Passed:
			vlog.Info("PASS %s (%s)", t.FullName, t.Elapsed.Round(time.Millisecond))
		default:
			vlog.Error("FAIL %s (%s)", t.FullName, t.Elapsed.Round(time.Millisecond))
		}
		logMu.Unlock()
		return true
	}

	if workers > 1 && len(parallelRuns) > 1 {
		sem := make(chan struct{}, workers)
		var wg sync.WaitGroup
		for _, p := range parallelRuns {
			cancelled := false
			select {
			case <-ctx.Done():
				cancelled = true
			case sem <- struct{}{}:
			}
			if cancelled {
				break
			}
			wg.Add(1)
			go func(run plannedTestRun) {
				defer wg.Done()
				defer func() { <-sem }()
				runOne(run, true)
			}(p)
		}
		wg.Wait()
	} else {
		for _, p := range parallelRuns {
			if !runOne(p, false) {
				break
			}
		}
	}

	for _, p := range serialRuns {
		if !runOne(p, false) {
			break
		}
	}

	if err := ctx.Err(); err != nil {
		var completed []TestResult
		for _, t := range tests {
			if t.Passed || t.NotRun || t.ExitCode != 0 || t.Signal != "" {
				completed = append(completed, t)
			}
		}
		return completed, err
	}

	vlog.Info("")
	failed := 0
	for _, test := range tests {
		if !test.Passed && !test.NotRun {
			failed++
		}
	}

	if failed > 0 {
		return tests, fmt.Errorf("%d test(s) failed", failed)
	}
	return tests, nil
}
