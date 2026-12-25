package pipeline

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

func buildTestFixture(t *testing.T, source string) (*RuntimeContext, *BuildResult) {
	t.Helper()
	skipWithoutHostTools(t)
	s := sessionFixture(t)
	delete(s.ctx.DepGraph.Packages, "//dep")
	s.ctx.DepGraph.Order = []string{"//app"}
	s.ctx.DepGraph.Roots = []string{"//app"}
	s.needed = map[string]bool{"//app": true}
	s.ctx.Context = context.Background()
	app := s.ctx.DepGraph.Packages["//app"]
	if err := os.WriteFile(filepath.Join(app.Source.Dir, "test_main.c"), []byte(source), 0644); err != nil {
		t.Fatal(err)
	}
	app.Pkg.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("check").SetKind(api.TargetBinary).AddFiles("test_main.c").SetTest(true)
	})
	if err := s.prepareAllPackages(); err != nil {
		t.Fatal(err)
	}
	if err := s.executeOnBuild(); err != nil {
		t.Fatal(err)
	}
	s.opts.IncludeTests = true
	result, err := s.buildAndRunPipeline()
	if err != nil {
		t.Fatal(err)
	}
	return s.ctx, result
}

func TestRunAllTestsSuccessAndFailure(t *testing.T) {
	ctx, result := buildTestFixture(t, `#include <stdio.h>
int main(void) { printf("hello test\n"); return 0; }
`)
	tests, err := RunAllTests(ctx.Context, result)
	if err != nil {
		t.Fatal(err)
	}
	if len(tests) != 1 || !tests[0].Passed || tests[0].FullName != "//app:check" || tests[0].ExitCode != 0 || tests[0].Signal != "" {
		t.Fatalf("tests = %+v", tests)
	}
	if !strings.Contains(tests[0].Output, "hello test") {
		t.Fatalf("test output = %q", tests[0].Output)
	}

	ctx, result = buildTestFixture(t, `#include <stdio.h>
int main(void) { printf("failing output\n"); return 7; }
`)
	tests, err = RunAllTests(ctx.Context, result)
	if err == nil || !strings.Contains(err.Error(), "1 test(s) failed") {
		t.Fatalf("failing RunAllTests err = %v", err)
	}
	if len(tests) != 1 || tests[0].Passed || tests[0].ExitCode != 7 || !strings.Contains(tests[0].Output, "failing output") {
		t.Fatalf("failing tests = %+v", tests)
	}

	ctx, result = buildTestFixture(t, `#include <stdio.h>
int main(void) { printf("missing optional prerequisite\n"); return 77; }
`)
	tests, err = RunAllTests(ctx.Context, result)
	if err != nil {
		t.Fatalf("skipping (77) RunAllTests err = %v", err)
	}
	if len(tests) != 1 || tests[0].Passed || !tests[0].NotRun || tests[0].ExitCode != 77 || tests[0].SkipReason == "" {
		t.Fatalf("skipping tests = %+v", tests)
	}

	filtered := *result
	filtered.BuildClosure.Active = map[string]bool{}
	if _, err := RunAllTests(ctx.Context, &filtered); !errors.Is(err, ErrNoTestTargets) {
		t.Fatalf("filtered empty closure err = %v, want ErrNoTestTargets", err)
	}
}

func TestRunAllTestsErrorsAndInterruption(t *testing.T) {
	ctx, result := buildTestFixture(t, `int main(void) { return 0; }
`)
	placement, ok := result.TargetPlacements["//app:check"]
	if !ok {
		t.Fatal("missing test target placement")
	}
	if err := os.Remove(placement.OutputPath); err != nil {
		t.Fatal(err)
	}
	if _, err := RunAllTests(ctx.Context, result); err == nil || !strings.Contains(err.Error(), "test binary missing") {
		t.Fatalf("missing binary err = %v", err)
	}

}

func TestRunAllTestsPlacementAndLayoutErrors(t *testing.T) {
	ctx, result := buildTestFixture(t, `int main(void) { return 0; }
`)
	savedPlacements := result.TargetPlacements
	result.TargetPlacements = nil
	if _, err := RunAllTests(ctx.Context, result); err == nil || !strings.Contains(err.Error(), "no build placement") {
		t.Fatalf("missing placement err = %v", err)
	}
	result.TargetPlacements = savedPlacements

	savedLayouts := result.Layouts
	result.Layouts = nil
	if _, err := RunAllTests(ctx.Context, result); err == nil || !strings.Contains(err.Error(), "no resolved package layout") {
		t.Fatalf("missing layout err = %v", err)
	}
	result.Layouts = savedLayouts

	canceled, cancel := context.WithCancel(ctx.Context)
	cancel()
	tests, err := RunAllTests(canceled, result)
	if !errors.Is(err, context.Canceled) || len(tests) != 0 {
		t.Fatalf("canceled RunAllTests = %d, %v", len(tests), err)
	}

	multi := *result
	multi.MultiUnit = true
	multi.Units = nil
	if _, err := RunAllTests(context.Background(), &multi); !errors.Is(err, ErrNoTestTargets) {
		t.Fatalf("multi-unit no tests err = %v", err)
	}
	multi.Units = []UnitBuildResult{{Name: "u"}}
	if _, err := RunAllTests(context.Background(), &multi); !errors.Is(err, ErrNoTestTargets) {
		t.Fatalf("multi-unit nil graph err = %v", err)
	}
}

func TestValidateTestProjectAndTestExitCode(t *testing.T) {
	s := sessionFixture(t)
	if err := ValidateTestProject(s.ctx); err != nil {
		t.Fatalf("ValidateTestProject = %v", err)
	}
	multi := *s.ctx
	multi.ResolvedConfig = &config.ResolvedProjectConfig{MultiUnit: true}
	if err := ValidateTestProject(&multi); err != nil {
		t.Fatalf("multi-unit ValidateTestProject = %v", err)
	}
	if code, signal := TestExitCode(nil); code != 0 || signal != "" {
		t.Fatalf("TestExitCode(nil) = %d %q", code, signal)
	}
	if code, signal := TestExitCode(errors.New("plain")); code != 1 || signal != "" {
		t.Fatalf("TestExitCode(error) = %d %q", code, signal)
	}
	if runtime.GOOS != "windows" {
		if sh, err := exec.LookPath("sh"); err == nil {
			out, runErr := exec.Command(sh, "-c", "exit 7").CombinedOutput()
			_ = out
			if code, signal := TestExitCode(runErr); code != 7 || signal != "" {
				t.Errorf("exit code = %d %q, want 7", code, signal)
			}
			_, signalErr := exec.Command(sh, "-c", "kill -TERM $$").CombinedOutput()
			if code, signal := TestExitCode(signalErr); code != -1 || signal == "" {
				t.Errorf("signal exit = %d %q, want -1 with signal", code, signal)
			}
		}
	}
	if got := BoundedTestOutput("  short output  "); got != "short output" {
		t.Fatalf("BoundedTestOutput short = %q", got)
	}
	if got := BoundedTestOutput(strings.Repeat("x", BuildTestOutputLimit)); len(got) != BuildTestOutputLimit {
		t.Fatalf("BoundedTestOutput boundary len = %d", len(got))
	}
}
