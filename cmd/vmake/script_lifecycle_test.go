package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spock2300/vmake/pkg/buildreport"
)

func scriptProject(t *testing.T, stage, body string) string {
	t.Helper()
	project := canonicalTempDir(t)
	code := func(name string) string {
		if name == stage {
			return body
		}
		return ""
	}
	writeExtensionFile(t, filepath.Join(project, "build.go"), fmt.Sprintf(`package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	%s
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetCompilerIndependent(true)
		%s
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		%s
		ctx.Target("action").SetKind(api.TargetVoid).SetBuildFunc(func(pkg *api.Package) error {
			%s
			return nil
		})
	})
	p.OnInstall(func(ctx *api.InstallContext) {
		%s
		ctx.AddInstalls("payload", "share/data")
	})
}`, code("Main"), code("OnConfig"), code("OnBuild"), code("SetBuildFunc"), code("OnInstall")))
	writeExtensionFile(t, filepath.Join(project, "payload"), "new")
	return project
}

func TestBuildReportUncaughtPanic(t *testing.T) {
	project := scriptProject(t, "Main", "")
	t.Chdir(project)
	app, _, _ := newTestApp(runEnv{VmakeDir: canonicalTempDir(t)})
	t.Cleanup(func() { _ = app.close() })
	func() {
		defer func() {
			if v := recover(); v != "unexpected panic" {
				t.Fatalf("lost panic: %v", v)
			}
		}()
		_ = app.withReport(buildreport.CommandBuild, func(r *buildreport.Report) error {
			r.Completed = true
			r.Artifacts = []buildreport.Artifact{{Target: "unfinished"}}
			panic("unexpected panic")
		})
	}()
	if r := loadBuildReport(t, project); r.Status != "failed" || !strings.Contains(r.Error, "unexpected panic") || len(r.Artifacts) != 0 {
		t.Fatalf("panic left status %q, error %q and artifacts %v", r.Status, r.Error, r.Artifacts)
	}
}

func TestScriptSyscallRefused(t *testing.T) {
	project := canonicalTempDir(t)
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main
import ("syscall"; "github.com/spock2300/vmake/pkg/api")
func Main(p *api.Package) { syscall.Exit(0) }`)
	out, stderr, code := runSubprocess(t, project, canonicalTempDir(t), nil, "build")
	if report := loadBuildReport(t, project); code != 1 || report.Status != "failed" || !strings.Contains(report.Error, `import "syscall" is not supported`) {
		t.Fatalf("exit=%d status=%q error=%q\n%s%s", code, report.Status, report.Error, out, stderr)
	}
}

func TestScriptTimeoutFlag(t *testing.T) {
	project := scriptProject(t, "Main", "")
	out, stderr, code := runCLI(t, project, "", nil, "--help")
	if code != 0 || !strings.Contains(out, "--script-timeout") {
		t.Errorf("root help: %d: %s%s", code, out, stderr)
	}
	for _, invalid := range []string{"-1s", "never"} {
		_, stderr, code = runCLI(t, project, "", nil, "build", "--script-timeout="+invalid)
		if code != 2 || !strings.Contains(stderr, "script-timeout") {
			t.Errorf("invalid duration %q: %d: %s", invalid, code, stderr)
		}
	}
}

func TestScriptExtensionCallbacks(t *testing.T) {
	for _, tc := range []struct{ main, run, want string }{
		{"for {}", "", "script timed out"},
		{"", "for {}", "script timed out"},
		{"", "os.Exit(0)", "os.Exit(0) is not allowed"},
	} {
		dir := canonicalTempDir(t)
		writeExtensionFlagsPlugin(t, dir, "fixturecmd", fmt.Sprintf(`package main
import ("os"; "github.com/spock2300/vmake/pkg/plugin"; "github.com/spf13/cobra")
func Main(ctx *plugin.Context) {
	%s
	ctx.AddSubCommand(&cobra.Command{Use:"show", Run:func(cmd *cobra.Command, args []string) { %s }})
}`, tc.main, tc.run))
		cmd := newSubprocess(t, "TestExtensionBootstrapChild", dir, []string{"VMAKE_TEST_EXT_DIR=" + dir, "VMAKE_TRUST_ALL=1"}, "fixturecmd", "show", "--script-timeout=200ms")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		cmd.Stdout = &stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		stop := time.AfterFunc(4*time.Second, func() { _ = cmd.Process.Kill() })
		err := cmd.Wait()
		stop.Stop()
		if err == nil || cmd.ProcessState.ExitCode() != 1 || !strings.Contains(stderr.String(), tc.want) {
			t.Errorf("plugin: %v %s; want %q", err, stderr.String(), tc.want)
		}
	}
}

func TestScriptTimeoutCallbackBoundaries(t *testing.T) {
	for stage, code := range map[string]string{
		"OnPackage":       `p.OnPackage(func(pkg *api.Package) { for {} })`,
		"OnApply":         `p.OnConfig(func(ctx *api.ConfigContext) { ctx.Option("opt").SetDefault(true).SetOnApply(func(ctx *api.ConfigContext, val any) { for {} }) })`,
		"OnConfigureDeps": `p.OnConfigureDeps(func(ctx *api.DepConfigContext) { for {} })`,
		"Generate":        `p.OnBuild(func(ctx *api.BuildContext) { ctx.Generate(func() error { for {}; return nil }) })`,
		"GenerateFile":    `p.OnBuild(func(ctx *api.BuildContext) { ctx.GenerateFile("test.h", func() ([]byte, error) { for {}; return nil, nil }) })`,
		"OnClean":         `p.OnClean(func(ctx *api.CleanContext) { for {} })`,
	} {
		t.Run(stage, func(t *testing.T) {
			project, state := scriptProject(t, "Main", code), canonicalTempDir(t)
			command := "build"
			if stage == "OnClean" {
				command = "clean"
			}
			cmd := newSubprocess(t, "TestExtensionBootstrapChild", project, []string{"VMAKE_TEST_EXT_DIR=" + state}, command, "--script-timeout=200ms")
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			stop := time.AfterFunc(4*time.Second, func() { _ = cmd.Process.Kill() })
			defer stop.Stop()
			if err := cmd.Wait(); err == nil || cmd.ProcessState.ExitCode() != 1 {
				t.Fatalf("%s timeout: %v", stage, err)
			}
			if command == "build" {
				if r := loadBuildReport(t, project); r.Status != "failed" || !strings.Contains(r.Error, "timed out") {
					t.Fatalf("%s: %+v", stage, r)
				}
			}
		})
	}
}

func TestScriptExitFailsBuildAndInstall(t *testing.T) {
	for _, stage := range []string{"Main", "OnBuild", "OnInstall"} {
		for _, call := range []string{"os.Exit(0)", "os.Exit(1)"} {
			t.Run(stage+"/"+call, func(t *testing.T) {
				project := scriptProject(t, stage, call)
				out, stderr, code := runSubprocess(t, project, canonicalTempDir(t), nil, "build", "-i")
				report := loadBuildReport(t, project)
				if code != 1 || !strings.Contains(out+stderr, call) || !strings.Contains(report.Error, call) || !strings.Contains(report.Error, "not allowed") || report.Status != "failed" || len(report.Artifacts) != 0 {
					t.Fatalf("exit=%d status=%q error=%q artifacts=%v\n%s%s", code, report.Status, report.Error, report.Artifacts, out, stderr)
				}
				if entries, err := os.ReadDir(filepath.Join(project, "install")); len(entries) != 0 || err != nil && !os.IsNotExist(err) {
					t.Fatalf("failed install left %v (%v)", entries, err)
				}
			})
		}
	}
}
