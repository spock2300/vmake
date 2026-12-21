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
	p.OnConfigureDeps(func(ctx *api.DepConfigContext) {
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
}`, code("Main"), code("OnConfig"), code("OnConfigureDeps"), code("OnBuild"), code("SetBuildFunc"), code("OnInstall")))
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

func TestScriptExtensionHelpAndUsageTimeouts(t *testing.T) {
	for _, tc := range []struct{ name, setup string }{
		{"help", "c.SetHelpFunc(func(cmd *cobra.Command, args []string) { for {} })"},
		{"usage", "c.SetUsageFunc(func(cmd *cobra.Command) error { for {}; return nil })"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := canonicalTempDir(t)
			runBody := `func(cmd *cobra.Command, args []string){}`
			if tc.name == "usage" {
				runBody = `func(cmd *cobra.Command, args []string){ if err := cmd.Usage(); err != nil { panic(err) } }`
			}
			writeExtensionFlagsPlugin(t, dir, "fixturecmd", fmt.Sprintf(`package main
import ("github.com/spock2300/vmake/pkg/plugin"; "github.com/spf13/cobra")
func Main(ctx *plugin.Context) {
	c := &cobra.Command{Use:"show", Run:%s}
	%s
	ctx.AddSubCommand(c)
}`, runBody, tc.setup))
			args := []string{"fixturecmd", "show"}
			if tc.name == "help" {
				args = append(args, "--help")
			}
			args = append(args, "--script-timeout=200ms")
			cmd := newSubprocess(t, "TestExtensionBootstrapChild", dir, []string{"VMAKE_TEST_EXT_DIR=" + dir, "VMAKE_TRUST_ALL=1"}, args...)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			cmd.Stdout = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			stop := time.AfterFunc(4*time.Second, func() { _ = cmd.Process.Kill() })
			err := cmd.Wait()
			stop.Stop()
			if err == nil || cmd.ProcessState.ExitCode() != 1 || !strings.Contains(stderr.String(), "script timed out") {
				t.Errorf("plugin %s: %v %s; want timeout", tc.name, err, stderr.String())
			}
		})
	}
}

func TestScriptExtensionFlagErrorTimeout(t *testing.T) {
	dir := canonicalTempDir(t)
	writeExtensionFlagsPlugin(t, dir, "fixturecmd", `package main
import ("github.com/spock2300/vmake/pkg/plugin"; "github.com/spf13/cobra")
func Main(ctx *plugin.Context) {
	c := &cobra.Command{Use:"show", Run:func(cmd *cobra.Command, args []string){}}
	c.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error { for {}; return err })
	ctx.AddSubCommand(c)
}`)
	cmd := newSubprocess(t, "TestExtensionBootstrapChild", dir, []string{"VMAKE_TEST_EXT_DIR=" + dir, "VMAKE_TRUST_ALL=1"}, "fixturecmd", "show", "--bogus", "--script-timeout=200ms")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Stdout = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := time.AfterFunc(4*time.Second, func() { _ = cmd.Process.Kill() })
	err := cmd.Wait()
	stop.Stop()
	if err == nil || cmd.ProcessState.ExitCode() != 1 || !strings.Contains(stderr.String(), "script timed out") {
		t.Errorf("plugin FlagErrorFunc: %v %s; want timeout", err, stderr.String())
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
		"KConfigRenderText": `p.OnConfig(func(ctx *api.ConfigContext) {
			k := ctx.KConfig("x")
			k.SetRoot("root")
			k.OnRenderText(func(values map[string]string, text string) api.RenderResult { for {} ; return api.RenderResult{Text: text} })
		})`,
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

func TestScriptUnsupportedExitImports(t *testing.T) {
	for _, tc := range []struct {
		path       string
		importLine string
		body       string
	}{
		{"flag", `import ("flag"; "github.com/spock2300/vmake/pkg/api")`, `flag.NewFlagSet("x", flag.ExitOnError).Parse([]string{"-h"})`},
		{"testing", `import ("testing"; "github.com/spock2300/vmake/pkg/api")`, `testing.Main(nil, nil, nil, nil)`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			project := canonicalTempDir(t)
			writeExtensionFile(t, filepath.Join(project, "build.go"), fmt.Sprintf(`package main
%s
func Main(p *api.Package) { %s }`, tc.importLine, tc.body))
			out, stderr, code := runSubprocess(t, project, canonicalTempDir(t), nil, "build")
			report := loadBuildReport(t, project)
			if code != 1 || report.Status != "failed" || report.Finished == "" ||
				!strings.Contains(report.Error, tc.path) || !strings.Contains(report.Error, "not supported") ||
				!strings.Contains(out+stderr, "not supported") || len(report.Artifacts) != 0 {
				t.Fatalf("exit=%d status=%q finished=%q error=%q artifacts=%v\n%s%s", code, report.Status, report.Finished, report.Error, report.Artifacts, out, stderr)
			}
		})
	}
}

func TestScriptLoggerFatalFailsBuild(t *testing.T) {
	for _, tc := range []struct {
		name    string
		imports string
		call    string
	}{
		{"default-fatal", `"log"`, `log.Default().Fatal("boom")`},
		{"default-fatalf", `"log"`, `log.Default().Fatalf("boom %d", 1)`},
		{"default-fatalln", `"log"`, `log.Default().Fatalln("boom")`},
		{"new-fatal", `"log"; "os"`, `log.New(os.Stderr, "", 0).Fatal("boom")`},
		{"new-fatalf", `"log"; "os"`, `log.New(os.Stderr, "", 0).Fatalf("boom %d", 1)`},
		{"top-fatal", `"log"`, `log.Fatal("boom")`},
		{"top-fatalf", `"log"`, `log.Fatalf("boom %d", 1)`},
		{"top-fatalln", `"log"`, `log.Fatalln("boom")`},
		{"typed-default", `"log"`, `var l *log.Logger = log.Default(); l.Fatal("boom")`},
		{"typed-new", `"log"; "os"`, `var l *log.Logger = log.New(os.Stderr, "", 0); l.Fatalln("boom")`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project := canonicalTempDir(t)
			writeExtensionFile(t, filepath.Join(project, "build.go"), fmt.Sprintf(`package main
import (%s; "github.com/spock2300/vmake/pkg/api")
func Main(p *api.Package) { %s }`, tc.imports, tc.call))
			out, stderr, code := runSubprocess(t, project, canonicalTempDir(t), nil, "build")
			report := loadBuildReport(t, project)
			if code != 1 || report.Status != "failed" || report.Finished == "" ||
				!strings.Contains(report.Error, "boom") || !strings.Contains(report.Error, "not allowed") ||
				strings.Contains(report.Error, "read-only inspection") || len(report.Artifacts) != 0 {
				t.Fatalf("exit=%d status=%q finished=%q error=%q artifacts=%v\n%s%s", code, report.Status, report.Finished, report.Error, report.Artifacts, out, stderr)
			}
		})
	}
}

func TestScriptKConfigHookExitFailsBuild(t *testing.T) {
	project := scriptProject(t, "Main", `p.OnConfig(func(ctx *api.ConfigContext) {
		k := ctx.KConfig("x")
		k.SetRoot("root")
		k.OnRenderText(func(values map[string]string, text string) api.RenderResult {
			os.Exit(0)
			return api.RenderResult{Text: text}
		})
	})`)
	out, stderr, code := runSubprocess(t, project, canonicalTempDir(t), nil, "build")
	report := loadBuildReport(t, project)
	if code != 1 || report.Status != "failed" || report.Finished == "" ||
		!strings.Contains(report.Error, "os.Exit(0)") || !strings.Contains(report.Error, "not allowed") || len(report.Artifacts) != 0 {
		t.Fatalf("exit=%d status=%q finished=%q error=%q artifacts=%v\n%s%s", code, report.Status, report.Finished, report.Error, report.Artifacts, out, stderr)
	}
}

func TestScriptSetBuildFuncExitDiagnostic(t *testing.T) {
	project := scriptProject(t, "SetBuildFunc", `os.Exit(0)`)
	out, stderr, code := runSubprocess(t, project, canonicalTempDir(t), nil, "build")
	report := loadBuildReport(t, project)
	if code != 1 || report.Status != "failed" || report.Finished == "" || len(report.Diagnostics) != 1 ||
		report.Diagnostics[0].Code != "VMAKE_E_SCRIPT" || report.Diagnostics[0].Package != "//" ||
		!strings.Contains(report.Error, "package //") || !strings.Contains(report.Error, "os.Exit(0)") {
		t.Fatalf("exit=%d report=%+v diagnostics=%+v\n%s%s", code, report.Status, report.Diagnostics, out, stderr)
	}
}

func TestScriptTimeoutArgParsing(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want time.Duration
	}{
		{"last duplicate wins", []string{"--script-timeout=1s", "build", "--script-timeout=2s"}, 2 * time.Second},
		{"space form", []string{"build", "--script-timeout", "1500ms", "--script-timeout=3s"}, 3 * time.Second},
		{"stops at dash dash", []string{"build", "--script-timeout=1s", "--", "--script-timeout=5s"}, time.Second},
		{"ignored after dash dash", []string{"build", "--", "--script-timeout=5s"}, 0},
		{"missing", []string{"build"}, 0},
		{"invalid last disables", []string{"build", "--script-timeout=1s", "--script-timeout=bad"}, 0},
		{"later valid wins", []string{"build", "--script-timeout=bad", "--script-timeout=2s"}, 2 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := scriptTimeoutArg(tc.args); got != tc.want {
				t.Fatalf("scriptTimeoutArg(%q) = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}

func TestScriptExtensionHookTimeouts(t *testing.T) {
	for _, tc := range []struct{ name, hook string }{
		{"args", `Args: func(cmd *cobra.Command, args []string) error { for {} },`},
		{"persistent-pre-run", `PersistentPreRun: func(cmd *cobra.Command, args []string) { for {} },`},
		{"persistent-pre-run-e", `PersistentPreRunE: func(cmd *cobra.Command, args []string) error { for {} },`},
		{"pre-run", `PreRun: func(cmd *cobra.Command, args []string) { for {} },`},
		{"pre-run-e", `PreRunE: func(cmd *cobra.Command, args []string) error { for {} },`},
		{"post-run", `PostRun: func(cmd *cobra.Command, args []string) { for {} },`},
		{"post-run-e", `PostRunE: func(cmd *cobra.Command, args []string) error { for {} },`},
		{"persistent-post-run", `PersistentPostRun: func(cmd *cobra.Command, args []string) { for {} },`},
		{"persistent-post-run-e", `PersistentPostRunE: func(cmd *cobra.Command, args []string) error { for {} },`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := canonicalTempDir(t)
			writeExtensionFlagsPlugin(t, dir, "fixturecmd", fmt.Sprintf(`package main
import ("github.com/spock2300/vmake/pkg/plugin"; "github.com/spf13/cobra")
func Main(ctx *plugin.Context) {
	ctx.AddSubCommand(&cobra.Command{Use:"show", %s Run:func(cmd *cobra.Command, args []string) {}})
}`, tc.hook))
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
			if err == nil || cmd.ProcessState.ExitCode() != 1 || !strings.Contains(stderr.String(), "script timed out") {
				t.Errorf("plugin hook: %v %s; want timeout", err, stderr.String())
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
