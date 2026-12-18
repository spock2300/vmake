package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
