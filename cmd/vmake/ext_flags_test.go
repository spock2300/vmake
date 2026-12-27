package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeExtensionFlagsPlugin(t *testing.T, dir, name, source string) {
	t.Helper()
	pluginDir := filepath.Join(dir, "extensions", "fixture", name)
	writeExtensionFile(t, filepath.Join(pluginDir, "plugin.json"), fmt.Sprintf(`{"name":%q,"entry":"main.go","enabled":true}`, name))
	writeExtensionFile(t, filepath.Join(pluginDir, "main.go"), source)
}

func TestExtensionGlobalFlagCallbacks(t *testing.T) {
	for _, flags := range []struct {
		name      string
		add       string
		jsonField string
	}{
		{"c", "AddGlobalCFlags", "globalCFlags"},
		{"cxx", "AddGlobalCxxFlags", "globalCxxFlags"},
		{"ld", "AddGlobalLdFlags", "globalLdFlags"},
		{"links", "AddGlobalLinks", "globalLinks"},
	} {
		t.Run(flags.name, func(t *testing.T) {
			dir := t.TempDir()
			project := filepath.Join(dir, "project")
			writeExtensionFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
    p.OnBuild(func(ctx *api.BuildContext) { ctx.Target("app").SetKind(api.TargetVoid) })
}
`)
			source := strings.NewReplacer("${ADD}", flags.add).Replace(`package main
import (
    "github.com/spock2300/vmake/pkg/plugin"
)
func Main(ctx *plugin.Context) {
    saved := ctx.${ADD}
    ctx.${ADD}("-Dfirst", "-Drepeat")
    saved("-Drepeat", "-Dlast")
}
`)
			writeExtensionFlagsPlugin(t, dir, "flags", source)
			out, err := extensionCommand(t, dir, project, "build", "-v")
			if err != nil {
				t.Fatalf("plugin flags build: %v\n%s", err, out)
			}
		})
	}
}

func TestExtensionFailedInitializationDiscardsRegistrations(t *testing.T) {
	dir := t.TempDir()
	writeExtensionFlagsPlugin(t, dir, "a-failed", `package main
import (
    "os"
    "github.com/spock2300/vmake/pkg/plugin"
    "github.com/spock2300/vmake/pkg/toolchain"
)
func Main(ctx *plugin.Context) {
    ctx.AddGlobalCFlags("initial-c")
    ctx.AddGlobalCxxFlags("initial-cxx")
    ctx.AddGlobalLdFlags("initial-ld")
    ctx.AddGlobalLinks("initial-link")
    if err := ctx.RegisterToolchain("failed-tool", &toolchain.Toolchain{Name:"failed-tool"}); err != nil { panic(err) }
    ctx.SetOnMissing("failed", func(name string) (*toolchain.Toolchain, error) {
        executable, err := os.Executable()
        if err != nil { return nil, err }
        return &toolchain.Toolchain{Name:name, Tools:toolchain.Tools{CC:executable, CXX:executable, AR:executable, LD:executable}}, nil
    })
    panic("expected initialization failure")
}
`)
	writeExtensionFlagsPlugin(t, dir, "z-observer", `package main
import (
    "fmt"
    "github.com/spf13/cobra"
    "github.com/spock2300/vmake/pkg/plugin"
)
func Main(ctx *plugin.Context) {
    ctx.AddSubCommand(&cobra.Command{Use:"show", Run:func(cmd *cobra.Command, args []string) {
        tcs := ctx.GetToolchains()
        if _, ok := tcs["failed-tool"]; ok { panic("failed plugin retained its toolchain") }
        fmt.Println("CLEAN_TOOLCHAINS=true")
    }})
}
`)
	out, err := extensionCommand(t, dir, dir, "z-observer", "show")
	if err != nil {
		t.Fatalf("observe failed plugin: %v\n%s", err, out)
	}
	for _, want := range []string{"expected initialization failure", "CLEAN_TOOLCHAINS=true"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	if _, err := extensionCommand(t, dir, dir, "toolchain", "show", "failed"); err == nil {
		t.Fatal("failed plugin retained its missing handler")
	}
}

func TestExtensionCommandUsesInvocationCwdAndAbsoluteContextDirs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("plugin fixture uses POSIX sh")
	}
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	project := filepath.Join(dir, "project")
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "marker"), []byte("caller-marker"), 0644); err != nil {
		t.Fatal(err)
	}
	pluginDir := filepath.Join(state, "extensions", "fixture", "cwdcheck")
	writeExtensionFile(t, filepath.Join(pluginDir, "plugin.json"), `{"name":"cwdcheck","entry":"main.go","enabled":true}`)
	writeExtensionFile(t, filepath.Join(pluginDir, "resource.txt"), "plugin-resource")
	writeExtensionFile(t, filepath.Join(pluginDir, "marker"), "plugin-marker")
	writeExtensionFile(t, filepath.Join(pluginDir, "main.go"), `package main

import (
    "fmt"
    "os"
    "os/exec"
    "path/filepath"

    "github.com/spock2300/vmake/pkg/plugin"
    "github.com/spf13/cobra"
)

func report(ctx *plugin.Context, stage string) {
    wd, err := os.Getwd()
    if err != nil { panic(err) }
    marker, err := os.ReadFile("marker")
    if err != nil { panic(err) }
    resource, err := os.ReadFile(filepath.Join(ctx.PluginDir, "resource.txt"))
    if err != nil { panic(err) }
    cmd := exec.Command("sh", "-c", "cat marker")
    out, err := cmd.Output()
    if err != nil { panic(err) }
    fmt.Printf("%s|%q|%q|%q|%q|%q|%q\n", stage, wd, string(marker), string(resource), ctx.PluginDir, ctx.RepoDir, string(out))
}

func Main(ctx *plugin.Context) {
    report(ctx, "MAIN")
    ctx.AddSubCommand(&cobra.Command{Use: "show", Run: func(cmd *cobra.Command, args []string) {
        report(ctx, "CMD")
    }})
}
`)
	out, err := extensionCommand(t, state, project, "cwdcheck", "show")
	if err != nil {
		t.Fatalf("plugin command: %v\n%s", err, out)
	}
	absProject, err := filepath.Abs(project)
	if err != nil {
		t.Fatal(err)
	}
	absPlugin, err := filepath.Abs(pluginDir)
	if err != nil {
		t.Fatal(err)
	}
	absRepo := filepath.Dir(absPlugin)
	if !filepath.IsAbs(absPlugin) || !filepath.IsAbs(absRepo) {
		t.Fatal("test expected absolute plugin paths")
	}
	for _, stage := range []string{"MAIN", "CMD"} {
		want := fmt.Sprintf("%s|%q|%q|%q|%q|%q|%q", stage, absProject, "caller-marker", "plugin-resource", absPlugin, absRepo, "caller-marker")
		if !strings.Contains(out, want) {
			t.Errorf("missing %s report %s:\n%s", stage, want, out)
		}
	}
}
