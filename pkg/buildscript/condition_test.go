package buildscript

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func TestLateCallbackCannotOverwriteCompilerCheck(t *testing.T) {
	dir := t.TempDir()
	src := Source{Name: "//app", Dir: dir, Path: filepath.Join(dir, "build.go"), Origin: api.SourceLocal}
	if err := os.WriteFile(src.Path, []byte(`package main
import "github.com/spock2300/vmake/pkg/api"
import "github.com/spock2300/vmake/pkg/toolchain"
func Main(p *api.Package){
 p.OnConfig(func(c *api.ConfigContext){
 c.SetCompilerIndependent(true)
 p.OnConfig(func(*api.ConfigContext){})
 })
 p.OnConfig(func(*api.ConfigContext){})
 p.OnConfig(func(c *api.ConfigContext){_ = toolchain.GetManager()})
}`), 0644); err != nil {
		t.Fatal(err)
	}
	p, err := LoadBuildScript(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := api.BindEvalConfig(p, src.Name, dir); err == nil || !strings.Contains(err.Error(), "GetManager") {
		t.Fatalf("compiler check: %v", err)
	}
}

func TestLateConditionalDependencyRejected(t *testing.T) {
	dir := t.TempDir()
	src := Source{Name: "//app", Dir: dir, Path: filepath.Join(dir, "build.go"), Origin: api.SourceLocal}
	if err := os.WriteFile(src.Path, []byte(`package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package){
 p.OnConfig(func(ctx *api.ConfigContext){p.AddRequiresIf(api.Enabled("flag"),"//late")})
}`), 0644); err != nil {
		t.Fatal(err)
	}
	p, err := LoadBuildScript(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = api.BindEvalConfig(p, src.Name, dir); err == nil || !strings.Contains(err.Error(), "Main") {
		t.Fatalf("late dependency declaration: %v", err)
	}
	if len(p.GetRequires().Get()) != 0 {
		t.Fatal("declaration changed after discovery")
	}
}

func TestLoadConditionalDependencyScript(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"function type", `var f api.RequireFunc; _ = f`, "AddRequiresIf"},
		{"similar name", `p.OnRequirements()`, "OnRequirements"},
		{"obsolete", `p.OnRequire(func(c *api.RequireContext){ c.AddRequires("//old") })`, "AddRequiresIf"},
		{"invalid", `p.AddRequiresIf(api.Condition{},"//a")`, "uninitialized"},
		{"cases", `p.AddRequiresBy("mode",api.Case("off"),api.Case("on",[]string{"//a","//b"}),api.Default("//other"))
p.AddRequiresIf(api.All(api.Enabled("enabled"),api.Not(api.In("mode","off","skip"))),"//c")`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			src := Source{Name: "//app", Dir: dir, Path: filepath.Join(dir, "build.go"), Origin: api.SourceLocal}
			if err := os.WriteFile(src.Path, []byte(`package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package){`+tc.body+`}`), 0644); err != nil {
				t.Fatal(err)
			}
			p, err := LoadBuildScript(src)
			if tc.name == "similar name" && err != nil && strings.Contains(err.Error(), "OnRequire was removed") {
				t.Fatal(err)
			}
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("want %q, got %v", tc.want, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for mode, want := range map[string]string{"off": "", "on": "//a//b//c", "skip": "//other"} {
				got := ""
				deps, err := api.BindActiveRequires(p, map[string]any{"mode": mode, "enabled": true}, nil)
				if err != nil {
					t.Fatal(err)
				}
				for _, d := range deps {
					got += d.Name
				}
				if got != want {
					t.Fatalf("%s: %s, want %s", mode, got, want)
				}
			}
		})
	}
}
