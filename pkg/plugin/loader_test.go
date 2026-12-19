package plugin

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestRunMainPreservesPanicError(t *testing.T) {
	cause := errors.New("initialization failed")
	loaded := &LoadedPlugin{Info: &Info{Name: "fixture"}, Entry: func(*Context) { panic(cause) }}
	if err := RunMain(loaded, &Context{}); !errors.Is(err, cause) {
		t.Fatalf("lost initialization error: %v", err)
	}
}

func writePluginFixture(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

const pluginJSON = `{
  "name": "demo",
  "version": "1.0.0",
  "description": "demo plugin",
  "entry": "src/main.go",
  "enabled": true
}
`

func TestPluginRestrictedProcessControl(t *testing.T) {
	for _, tc := range []struct{ code, want string }{
		{`import "os"; func Main(ctx *plugin.Context) { os.Exit(0) }`, "os.Exit(0) is not allowed"},
		{`import "syscall"; func Main(ctx *plugin.Context) { syscall.Exit(0) }`, `import "syscall" is not supported`},
		{`import "flag"; func Main(ctx *plugin.Context) { flag.NewFlagSet("x", flag.ExitOnError).Parse([]string{"-h"}) }`, `import "flag" is not supported`},
		{`import "testing"; func Main(ctx *plugin.Context) { testing.Main(nil, nil, nil, nil) }`, `import "testing" is not supported`},
		{`import "log"; func Main(ctx *plugin.Context) { log.Default().Fatal("boom") }`, `log.Logger.Fatal is not allowed`},
		{`import "os"; func bad(f *os.File) { f.Chdir() }`, "File.Chdir"},
	} {
		dir := t.TempDir()
		writePluginFixture(t, dir, map[string]string{
			"plugin.json": pluginJSON,
			"src/main.go": `package main; import "github.com/spock2300/vmake/pkg/plugin"; ` + tc.code,
		})
		loaded, err := Load(dir)
		if err == nil {
			err = RunMain(loaded, &Context{})
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: %v, want %q", tc.code, err, tc.want)
		}
	}
}

func TestLoad_BasicCommand(t *testing.T) {
	dir := t.TempDir()
	writePluginFixture(t, dir, map[string]string{
		"plugin.json": pluginJSON,
		"src/main.go": `package main

import (
	"github.com/spock2300/vmake/pkg/plugin"
	"github.com/spf13/cobra"
)

func Main(ctx *plugin.Context) {
	ctx.AddSubCommand(&cobra.Command{
		Use:   "greet",
		Short: "greeting",
		Run: func(cmd *cobra.Command, args []string) {
			ctx.AddGlobalCFlags("-greet")
		},
	})
}
`,
	})

	loaded, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Info.Name != "demo" {
		t.Fatalf("plugin name = %q, want demo", loaded.Info.Name)
	}

	root := &cobra.Command{Use: "demo"}
	var gotCFlags []string
	ctx := &Context{
		PluginDir: dir,
		AddSubCommand: func(cmd *cobra.Command) {
			root.AddCommand(cmd)
		},
		AddGlobalCFlags: func(flags ...string) {
			gotCFlags = append(gotCFlags, flags...)
		},
	}
	RunMain(loaded, ctx)

	if len(root.Commands()) != 1 {
		t.Fatalf("expected 1 subcommand, got %d", len(root.Commands()))
	}
	root.SetArgs([]string{"greet"})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(gotCFlags) != 1 || gotCFlags[0] != "-greet" {
		t.Fatalf("Run closure side effect not observed, gotCFlags=%v", gotCFlags)
	}
}

func TestLoad_ArgsValidator(t *testing.T) {
	dir := t.TempDir()
	writePluginFixture(t, dir, map[string]string{
		"plugin.json": pluginJSON,
		"src/main.go": `package main

import (
	"github.com/spock2300/vmake/pkg/plugin"
	"github.com/spf13/cobra"
)

func Main(ctx *plugin.Context) {
	ctx.AddSubCommand(&cobra.Command{
		Use:  "flash",
		Args: cobra.ExactArgs(1),
		Run:  func(cmd *cobra.Command, args []string) {},
	})
}
`,
	})

	loaded, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	root := &cobra.Command{Use: "demo"}
	ctx := &Context{
		PluginDir: dir,
		AddSubCommand: func(cmd *cobra.Command) {
			root.AddCommand(cmd)
		},
	}
	RunMain(loaded, ctx)

	root.SetArgs([]string{"flash"})
	if err := root.Execute(); err == nil {
		t.Fatal("expected ExactArgs(1) to reject 0 args")
	}
}

func TestLoad_Flags(t *testing.T) {
	dir := t.TempDir()
	writePluginFixture(t, dir, map[string]string{
		"plugin.json": pluginJSON,
		"src/main.go": `package main

import (
	"github.com/spock2300/vmake/pkg/plugin"
	"github.com/spf13/cobra"
)

func Main(ctx *plugin.Context) {
	var name string
	cmd := &cobra.Command{
		Use:  "say",
		Run: func(cmd *cobra.Command, args []string) {
			ctx.AddGlobalCFlags(name)
		},
	}
	cmd.Flags().StringVarP(&name, "name", "n", "world", "name")
	ctx.AddSubCommand(cmd)
}
`,
	})

	loaded, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	root := &cobra.Command{Use: "demo"}
	var gotFlags []string
	ctx := &Context{
		PluginDir: dir,
		AddSubCommand: func(cmd *cobra.Command) {
			root.AddCommand(cmd)
		},
		AddGlobalCFlags: func(flags ...string) {
			gotFlags = append(gotFlags, flags...)
		},
	}
	RunMain(loaded, ctx)

	root.SetArgs([]string{"say", "-n", "alice"})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(gotFlags) != 1 || gotFlags[0] != "alice" {
		t.Fatalf("flag not parsed: gotFlags=%v", gotFlags)
	}
}

func TestLoad_MultiFile(t *testing.T) {
	dir := t.TempDir()
	writePluginFixture(t, dir, map[string]string{
		"plugin.json": pluginJSON,
		"src/main.go": `package main

import (
	"github.com/spock2300/vmake/pkg/plugin"
)

func Main(ctx *plugin.Context) {
	ctx.AddGlobalCFlags(commonFlag())
}
`,
		"src/helpers.go": `package main

func commonFlag() string {
	return "-from-helper"
}
`,
	})

	loaded, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	var gotFlags []string
	ctx := &Context{
		PluginDir: dir,
		AddGlobalCFlags: func(flags ...string) {
			gotFlags = append(gotFlags, flags...)
		},
	}
	RunMain(loaded, ctx)

	if len(gotFlags) != 1 || gotFlags[0] != "-from-helper" {
		t.Fatalf("multi-file call failed: gotFlags=%v", gotFlags)
	}
}

func TestLoad_WrongMainSignature(t *testing.T) {
	dir := t.TempDir()
	writePluginFixture(t, dir, map[string]string{
		"plugin.json": pluginJSON,
		"src/main.go": `package main

func Main() {}
`,
	})

	_, err := Load(dir)
	if err == nil {
		t.Fatal("expected error for wrong Main signature")
	}
}

func TestLoadSelectsHostSources(t *testing.T) {
	dir := t.TempDir()
	writePluginFixture(t, dir, map[string]string{
		"plugin.json": pluginJSON,
		"src/main.go": `package main
import "github.com/spock2300/vmake/pkg/plugin"
func Main(ctx *plugin.Context) { ctx.AddGlobalCFlags(hostFlag()) }
`,
		"src/host_" + runtime.GOOS + "_" + runtime.GOARCH + ".go": "package main\nfunc hostFlag() string { return \"-host\" }\n",
		"src/other.go": "//go:build !" + runtime.GOOS + "\n\npackage main\nfunc hostFlag() string { return \"-other\" }\n",
		"src/cgo.go":   "//go:build cgo\n\npackage main\nfunc hostFlag() string { return \"-cgo\" }\n",
	})
	loaded, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	var flags []string
	RunMain(loaded, &Context{AddGlobalCFlags: func(values ...string) { flags = append(flags, values...) }})
	if len(flags) != 1 || flags[0] != "-host" {
		t.Fatalf("host flags = %v", flags)
	}
}

func TestPluginScriptFSBaseTracksProcessCwd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture uses POSIX sh")
	}
	caller := t.TempDir()
	pluginDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(caller, "marker"), []byte("caller-marker"), 0644); err != nil {
		t.Fatal(err)
	}
	writePluginFixture(t, pluginDir, map[string]string{
		"plugin.json":    pluginJSON,
		"resource.txt":   "plugin-resource",
		"src/marker.txt": "plugin-marker",
		"src/main.go": `package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/spock2300/vmake/pkg/plugin"
	"github.com/spf13/cobra"
)

func check(ctx *plugin.Context, stage string) {
	wd, err := os.Getwd()
	if err != nil { panic(err) }
	marker, err := os.ReadFile("marker")
	if err != nil { panic(err) }
	resource, err := os.ReadFile(filepath.Join(ctx.PluginDir, "resource.txt"))
	if err != nil { panic(err) }
	cmd := exec.Command("sh", "-c", "cat marker")
	out, err := cmd.Output()
	if err != nil { panic(err) }
	fmt.Printf("%s=%s|%s|%s|%s|%s|%s\n", stage, wd, marker, resource, ctx.PluginDir, ctx.RepoDir, out)
}

func Main(ctx *plugin.Context) {
	check(ctx, "MAIN")
	ctx.AddSubCommand(&cobra.Command{Use: "run", Run: func(cmd *cobra.Command, args []string) {
		check(ctx, "CMD")
	}})
}
`,
	})
	t.Chdir(caller)
	loaded, err := Load(pluginDir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	root := &cobra.Command{Use: "demo"}
	ctx := &Context{PluginDir: pluginDir, RepoDir: filepath.Dir(pluginDir), AddSubCommand: func(cmd *cobra.Command) { root.AddCommand(cmd) }}
	if err := RunMain(loaded, ctx); err != nil {
		t.Fatalf("RunMain: %v", err)
	}
	root.SetArgs([]string{"run"})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
}
