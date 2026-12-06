package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// writePreambleProject writes a project whose OnBuild body is onBuild. The
// target is a void callback so inspection never needs compilers.
func writePreambleProject(t *testing.T, onBuild string) string {
	t.Helper()
	project := filepath.Join(t.TempDir(), "proj")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import (
	"fmt"
	"os"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
`+onBuild+`
		ctx.Target("app").SetKind(api.TargetVoid)
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "src", "main.c"), "int main(void) { return 0; }\n")
	return project
}

// TestInspectionQuietPolicy pins the preamble's quiet rules: machine output
// (inspect) keeps stdout pure, a human command (query) still shows in-process
// prints, and a child process' output is silenced in both. The fixture forces
// dry-run off so the child really runs; the marker file proves it, which keeps
// the assertion from passing vacuously.
// TestInspectionBlockedWriteReported pins how each command reports a write the
// read-only inspection scope refused.
// TestInspectionStageFailureExitCodes pins the stage-failure mapping each
// command applies to the shared preamble.
func TestInspectionStageFailureExitCodes(t *testing.T) {
	project := filepath.Join(t.TempDir(), "proj")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		panic("config exploded")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid)
	})
}
`)
	for _, args := range [][]string{
		{"inspect"},
		{"query", "targets"},
		{"check-symbols"},
		{"deps", "graph"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			stdout, stderr, code := runInspectCommand(t, project, args...)
			if code != 1 {
				t.Fatalf("exit=%d, want 1 (stderr %q)", code, stderr)
			}
			if !strings.Contains(stderr, "config exploded") {
				t.Fatalf("stderr = %q, want the config panic", stderr)
			}
			if args[0] == "inspect" {
				var envelope struct {
					Status      string `json:"status"`
					Diagnostics []struct {
						Code    string `json:"code"`
						Message string `json:"message"`
					} `json:"diagnostics"`
				}
				if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
					t.Fatalf("inspect envelope is not JSON: %v\n%s", err, stdout)
				}
				if envelope.Status != "error" || len(envelope.Diagnostics) == 0 {
					t.Fatalf("envelope = %+v, want status error with a diagnostic", envelope)
				}
				if envelope.Diagnostics[0].Code != "VMAKE_E_INSPECT" {
					t.Fatalf("diagnostic code = %q", envelope.Diagnostics[0].Code)
				}
			}
		})
	}
}
