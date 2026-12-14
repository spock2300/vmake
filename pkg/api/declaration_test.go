package api

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestDeclarationRejectsCommandBeforeExecution(t *testing.T) {
	dir := t.TempDir()
	tool, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "ran")
	t.Setenv("VMAKE_TEST_COMMAND_MARKER", marker)
	args := []string{"-test.run=^TestDeclarationCommandMarker$"}
	for op, call := range map[string]BuildFunc{
		"Run":            func(c *BuildContext) { c.Run(tool, args...) },
		"Exec":           func(c *BuildContext) { c.Exec(tool, args...) },
		"RunEnv":         func(c *BuildContext) { _ = c.RunEnv(nil, tool, args...) },
		"RunIn":          func(c *BuildContext) { c.RunIn(dir, tool, args...) },
		"Make":           func(c *BuildContext) { _ = c.Make() },
		"Configure":      func(c *BuildContext) { _ = c.Configure() },
		"EnsureConfig":   func(c *BuildContext) { c.EnsureConfig(dir) },
		"CMakeConfigure": func(c *BuildContext) { c.CMakeConfigure() },
		"CMakeBuild":     func(c *BuildContext) { c.CMakeBuild() },
		"CMakeInstall":   func(c *BuildContext) { c.CMakeInstall() },
	} {
		t.Run(op, func(t *testing.T) {
			for _, draft := range []bool{false, true} {
				for _, tc := range []*toolchain.Toolchain{nil, {Name: "host"}} {
					for _, ctx := range []context.Context{nil, t.Context()} {
						facts := testBuildFacts(NewPackage().OnBuild(call), "//app", dir, dir)
						facts.Toolchain, facts.Context = tc, ctx
						_, err := BindEvalBuild(BindBuildInput{Facts: facts, DraftCheck: draft})
						var script *BuildScriptError
						if !errors.As(err, &script) || script.Package != "//app" || script.Op != op || !strings.Contains(err.Error(), "SetBuildFunc") || draft && !strings.Contains(err.Error(), "read-only") {
							t.Fatalf("draft=%t tc=%t ctx=%t: %v", draft, tc != nil, ctx != nil, err)
						}
						if _, err := os.Stat(marker); !os.IsNotExist(err) {
							t.Fatal("command executed")
						}
					}
				}
			}
		})
	}
}

func TestDeclarationCommandMarker(t *testing.T) {
	if marker := os.Getenv("VMAKE_TEST_COMMAND_MARKER"); marker != "" {
		if err := os.WriteFile(marker, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
}
