//go:build !windows

package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spock2300/vmake/internal/flock"
	"github.com/spock2300/vmake/internal/jsonio"
	"github.com/spock2300/vmake/pkg/buildreport"
)

func TestScriptInterrupt(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		for _, stage := range []string{"Main", "OnConfig", "OnBuild", "OnConfigureDeps", "SetBuildFunc", "OnInstall"} {
			t.Run(stage+"/"+sig.String(), func(t *testing.T) {
				checkScriptTermination(t, "build", stage, sig)
			})
		}
	}
	t.Run("test", func(t *testing.T) { checkScriptTermination(t, "test", "OnBuild", syscall.SIGINT) })
	t.Run("test/OnConfigureDeps", func(t *testing.T) { checkScriptTermination(t, "test", "OnConfigureDeps", syscall.SIGINT) })
	t.Run("rebuild", func(t *testing.T) { checkScriptTermination(t, "rebuild", "OnBuild", syscall.SIGINT) })
}

func TestScriptInterruptRepeatedSignalFinalizes(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			project := scriptProject(t, "OnBuild", `if _, err := os.Stat("block"); err == nil {
	if err := os.WriteFile("ready", []byte("ready"), 0644); err != nil { panic(err) }
	for {}
	os.WriteFile("late", []byte("ran"), 0644)
}`)
			writeExtensionFile(t, filepath.Join(project, "block"), "block")
			cmd := newSubprocess(t, "TestExtensionBootstrapChild", project, []string{"VMAKE_TEST_EXT_DIR=" + canonicalTempDir(t)}, "build")
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			var output bytes.Buffer
			cmd.Stdout, cmd.Stderr = &output, &output
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			defer func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }()
			waitSourceInterruptReady(t, filepath.Join(project, "ready"), done, &output)
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				failure, ok := err.(*exec.ExitError)
				if !ok || failure.ExitCode() != 128+int(sig) || !strings.Contains(output.String(), "interrupted during script execution") {
					t.Fatalf("exit=%v want %d and interrupted message\n%s", err, 128+int(sig), output.String())
				}
			case <-time.After(5 * time.Second):
				t.Fatal("script did not exit after repeated signal")
			}
			var report buildreport.Report
			if err := jsonio.Load(buildreport.ReportPath(project), &report); err != nil ||
				report.Status != "cancelled" || report.Finished == "" || !strings.Contains(report.Error, "interrupted during script execution") || len(report.Artifacts) != 0 {
				t.Fatalf("terminal report: %+v, %v", report, err)
			}
			if _, err := os.Stat(filepath.Join(project, "late")); !os.IsNotExist(err) {
				t.Errorf("callback continued after repeated signal: %v", err)
			}
			if err := os.Remove(filepath.Join(project, "block")); err != nil {
				t.Fatal(err)
			}
			if out, stderr, code := runSubprocess(t, project, canonicalTempDir(t), nil, "build"); code != 0 {
				t.Fatalf("retry: %d %s%s", code, out, stderr)
			}
		})
	}
}

func TestScriptKConfigHookInterrupt(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			project := scriptProject(t, "Main", `p.OnConfig(func(ctx *api.ConfigContext) {
				k := ctx.KConfig("x")
				k.SetRoot("root")
				k.OnRenderText(func(values map[string]string, text string) api.RenderResult {
					if _, err := os.Stat("block"); err == nil {
						if err := os.WriteFile("ready", []byte("ready"), 0644); err != nil { panic(err) }
						for {}
						os.WriteFile("late", []byte("ran"), 0644)
					}
					return api.RenderResult{Text: text}
				})
			})`)
			writeExtensionFile(t, filepath.Join(project, "root", "Kconfig"), "config X\n\tbool \"x\"\n")
			writeExtensionFile(t, filepath.Join(project, "block"), "block")
			cmd := newSubprocess(t, "TestExtensionBootstrapChild", project, []string{"VMAKE_TEST_EXT_DIR=" + canonicalTempDir(t)}, "build")
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			var output bytes.Buffer
			cmd.Stdout, cmd.Stderr = &output, &output
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			defer func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }()
			waitSourceInterruptReady(t, filepath.Join(project, "ready"), done, &output)
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				failure, ok := err.(*exec.ExitError)
				if !ok || failure.ExitCode() != 128+int(sig) || !strings.Contains(output.String(), "interrupted during script execution") {
					t.Fatalf("exit=%v want %d and interrupted message\n%s", err, 128+int(sig), output.String())
				}
			case <-time.After(5 * time.Second):
				t.Fatal("KConfig hook did not exit after signal")
			}
			var report buildreport.Report
			if err := jsonio.Load(buildreport.ReportPath(project), &report); err != nil ||
				report.Status != "cancelled" || report.Finished == "" || !strings.Contains(report.Error, "interrupted during script execution") || len(report.Artifacts) != 0 {
				t.Fatalf("terminal report: %+v, %v", report, err)
			}
			if _, err := os.Stat(filepath.Join(project, "late")); !os.IsNotExist(err) {
				t.Errorf("KConfig hook continued after signal: %v", err)
			}
			if err := os.Remove(filepath.Join(project, "block")); err != nil {
				t.Fatal(err)
			}
			if out, stderr, code := runSubprocess(t, project, canonicalTempDir(t), nil, "build"); code != 0 {
				t.Fatalf("retry: %d %s%s", code, out, stderr)
			}
		})
	}
}

func TestScriptTimeout(t *testing.T) {
	for _, stage := range []string{"Main", "OnConfig", "OnBuild", "OnConfigureDeps", "SetBuildFunc", "OnInstall"} {
		t.Run(stage, func(t *testing.T) { checkScriptTermination(t, "build", stage, 0) })
	}
	t.Run("test", func(t *testing.T) { checkScriptTermination(t, "test", "OnBuild", 0) })
	t.Run("test/OnConfigureDeps", func(t *testing.T) { checkScriptTermination(t, "test", "OnConfigureDeps", 0) })
	t.Run("rebuild", func(t *testing.T) { checkScriptTermination(t, "rebuild", "OnBuild", 0) })
	t.Run("rebuild/OnConfigureDeps", func(t *testing.T) { checkScriptTermination(t, "rebuild", "OnConfigureDeps", 0) })
}

func TestScriptTimeoutReapsCommands(t *testing.T) {
	for _, call := range []string{
		`ctx.RunIn(ctx.SourceDir(), "/bin/sh", "worker")`,
		`exec.Command("/bin/sh", "worker").Run()`,
		`exec.CommandContext(context.Background(), "/bin/sh", "worker").Run()`,
	} {
		t.Run(strings.Split(call, "(")[0], func(t *testing.T) {
			project := canonicalTempDir(t)
			writeExtensionFile(t, filepath.Join(project, "worker"), "echo $$ > worker.pid\nexec sleep 15\n")
			writeExtensionFile(t, filepath.Join(project, "build.go"), fmt.Sprintf(`package main
import ("os/exec"; "context"; "github.com/spock2300/vmake/pkg/api")
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) { ctx.SetCompilerIndependent(true) })
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("action").SetKind(api.TargetVoid).SetBuildFunc(func(pkg *api.Package) error {
			%s
			return nil
		})
	})
}`, call))
			out, stderr, code := runSubprocess(t, project, canonicalTempDir(t), nil, "--script-timeout=300ms", "build")
			data, err := os.ReadFile(filepath.Join(project, "worker.pid"))
			if err != nil {
				t.Fatalf("worker did not run: %v\n%s%s", err, out, stderr)
			}
			pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil || pid <= 0 {
				t.Fatalf("invalid pid %q", data)
			}
			if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
				_ = syscall.Kill(pid, syscall.SIGKILL)
				t.Fatalf("worker %d survived script timeout: %v", pid, err)
			}
			if code != 1 || !strings.Contains(stderr, "script timed out") || loadBuildReport(t, project).Status != "failed" {
				t.Fatalf("exit %d: %s%s", code, out, stderr)
			}
		})
	}
}

func checkScriptTermination(t *testing.T, command, stage string, sig syscall.Signal) {
	t.Helper()
	body := `if _, err := os.Stat("block"); err == nil {
	if err := os.WriteFile("ready", []byte("ready"), 0644); err != nil { panic(err) }
	for {}
	os.WriteFile("late", []byte("ran"), 0644)
}`
	if stage == "OnConfigureDeps" {
		// openProject runs two OnConfigureDeps previews before configuration
		// facts are staged; block on the PrepareBuild invocation so the terminal
		// report must retain staged config identity.
		body = `if _, err := os.Stat("block"); err == nil {
	if _, err := os.Stat("once2"); err == nil {
		if err := os.WriteFile("ready", []byte("ready"), 0644); err != nil { panic(err) }
		for {}
		os.WriteFile("late", []byte("ran"), 0644)
	}
	if _, err := os.Stat("once1"); err == nil {
		if err := os.WriteFile("once2", []byte("once"), 0644); err != nil { panic(err) }
	} else if err := os.WriteFile("once1", []byte("once"), 0644); err != nil { panic(err) }
}`
	}
	project := scriptProject(t, stage, body)
	state := canonicalTempDir(t)
	args := []string{command}
	if command == "test" {
		writeExtensionFile(t, buildreport.ReportPath(project), "previous build")
	} else {
		args = append(args, "-i")
	}
	installed := filepath.Join(project, "install", "share", "data")
	if stage == "OnInstall" {
		if out, stderr, code := runSubprocess(t, project, state, nil, args...); code != 0 {
			t.Fatalf("initial install: %d %s%s", code, out, stderr)
		}
		writeExtensionFile(t, installed, "original")
	}
	writeExtensionFile(t, filepath.Join(project, "block"), "block")
	wantCode, wantStatus, message := 1, "failed", "script timed out after 200ms"
	limit := 2 * time.Second
	if sig == 0 {
		args = append(args, "--script-timeout", "200ms")
	} else {
		wantCode, wantStatus, message = 128+int(sig), "cancelled", "interrupted during script execution"
		limit += 2 * time.Second
	}
	cmd := newSubprocess(t, "TestExtensionBootstrapChild", project, []string{"VMAKE_TEST_EXT_DIR=" + state}, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	defer func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }()
	waitSourceInterruptReady(t, filepath.Join(project, "ready"), done, &output)
	if sig != 0 {
		if err := cmd.Process.Signal(sig); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case err := <-done:
		failure, ok := err.(*exec.ExitError)
		if !ok || failure.ExitCode() != wantCode || !strings.Contains(output.String(), message) {
			t.Fatalf("exit=%v want %d and %q\n%s", err, wantCode, message, output.String())
		}
	case <-time.After(limit):
		t.Fatalf("script still running after %s", limit)
	}
	var report buildreport.Report
	if err := jsonio.Load(buildreport.ReportPathFor(project, command), &report); err != nil || report.Status != wantStatus || !strings.Contains(report.Error, message) || len(report.Artifacts) != 0 || report.Finished == "" {
		t.Fatalf("terminal report: %+v, %v", report, err)
	}
	if stage == "OnBuild" || stage == "OnConfigureDeps" {
		if report.ConfigFile != "configs/default.json" || len(report.ConfigSHA256) != 64 ||
			report.Toolchain != "host" || report.Optimization != "0" || !report.DebugInfo || !report.Assertions ||
			report.Global["optimization"] != "0" || report.Global["debug_info"] != "on" ||
			report.Global["assertions"] != "on" || report.Global["toolchain"] != "host" {
			t.Fatalf("preflight termination report lost configuration identity: %+v", report)
		}
	}
	if sig == 0 && (len(report.Diagnostics) == 0 || report.Diagnostics[0].Code != "VMAKE_E_SCRIPT_TIMEOUT") {
		t.Errorf("timeout diagnostics: %+v", report.Diagnostics)
	}
	if _, err := os.Stat(filepath.Join(project, "late")); !os.IsNotExist(err) {
		t.Errorf("callback continued after cancellation: %v", err)
	}
	if command == "test" {
		if data, err := os.ReadFile(buildreport.ReportPath(project)); err != nil || string(data) != "previous build" {
			t.Fatal("test command replaced the existing build report")
		}
	}
	if stage == "OnInstall" {
		if data, err := os.ReadFile(installed); err != nil || string(data) != "original" {
			t.Fatalf("previous installation changed: %q, %v", data, err)
		}
	}
	lockCtx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	lock, err := flock.AcquireContext(lockCtx, filepath.Join(project, ".vmake", "_locks", "project.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(project, "block")); err != nil {
		t.Fatal(err)
	}
	if command == "build" {
		if out, stderr, code := runSubprocess(t, project, state, nil, args...); code != 0 {
			t.Fatalf("retry: %d %s%s", code, out, stderr)
		}
		if data, err := os.ReadFile(installed); err != nil || string(data) != "new" {
			t.Fatalf("retry install: %q, %v", data, err)
		}
	}
}
