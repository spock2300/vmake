package pipeline

import (
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
)

func TestConfigContextWhenPipelineValidationAndEval(t *testing.T) {
	t.Run("rejects unknown option even with zero local options", func(t *testing.T) {
		s := sessionFixture(t)
		s.ctx.DepGraph.Packages["//dep"].Pkg.OnConfig(func(ctx *api.ConfigContext) {
			ctx.When(api.Enabled("ghost_opt"), func(ctx *api.ConfigContext) {
				ctx.AddGlobalCFlags("-DGHOST")
			})
		})
		err := CollectStaticConfig(s.ctx)
		if err == nil || !strings.Contains(err.Error(), "//dep") || !strings.Contains(err.Error(), "ghost_opt") {
			t.Fatalf("expected ghost_opt validation failure, got %v", err)
		}
	})

	t.Run("evaluates global flags and visibility in declaration order", func(t *testing.T) {
		s := sessionFixture(t)
		app := s.ctx.DepGraph.Packages["//app"]
		app.Pkg.OnConfig(func(ctx *api.ConfigContext) {
			ctx.Option("fast").SetDefault(false)
			ctx.AddGlobalCFlags("-DA")
			ctx.When(api.Enabled("fast"), func(ctx *api.ConfigContext) {
				ctx.AddGlobalCFlags("-DB")
				ctx.SetDefaultVisibilityHidden()
			})
			ctx.AddGlobalCFlags("-DC")
		})

		if err := Configure(s.ctx); err != nil {
			t.Fatal(err)
		}
		needed := NeededSet{"//app": true, "//dep": true}
		cflags, _, _, _ := neededGlobalFlags(s.ctx, needed)
		if want := []string{"-DA", "-DC"}; !reflect.DeepEqual(cflags, want) {
			t.Fatalf("default cflags = %v, want %v", cflags, want)
		}
		if packageVisibilityHidden(s.ctx, "//app") {
			t.Fatal("visibilityHidden = true when fast=false")
		}

		config.SetEntry(s.ctx.Config, "//app", &config.EntryConfig{
			Options: map[string]any{"fast": true},
		})
		if err := ApplyConfigured(s.ctx); err != nil {
			t.Fatal(err)
		}
		cflags, _, _, _ = neededGlobalFlags(s.ctx, needed)
		if want := []string{"-DA", "-DB", "-DC"}; !reflect.DeepEqual(cflags, want) {
			t.Fatalf("fast=true cflags = %v, want %v", cflags, want)
		}
		if !packageVisibilityHidden(s.ctx, "//app") {
			t.Fatal("visibilityHidden = false when fast=true")
		}
	})
}

func TestLookupDepSourceDirAndSkippedVoidTestRunner(t *testing.T) {
	s := sessionFixture(t)
	s.ctx.DepGraph.Packages["//app"].Deps = []string{"//dep"}
	s.ctx.DepGraph.Packages["//other"] = s.ctx.DepGraph.Packages["//dep"]
	if dir, ok := lookupDepSourceDir(s.ctx, "//app", "//dep", func(pkg string, _ *resolver.PackageNode) string {
		return "/tree/" + pkg
	}); !ok || dir != "/tree///dep" {
		t.Fatalf("lookupDepSourceDir(//dep) = (%q, %v)", dir, ok)
	}
	if dir, ok := lookupDepSourceDir(s.ctx, "//app", "//other", func(pkg string, _ *resolver.PackageNode) string {
		return "/tree/" + pkg
	}); ok || dir != "" {
		t.Fatalf("lookupDepSourceDir(//other) = (%q, %v), want (\"\", false)", dir, ok)
	}

	voidTest := api.NewTargetRegistry().Target("hw_smoke").SetKind(api.TargetVoid).SetTest(true).SetSkip("no board")
	g, err := build.NewBuildGraph(map[string]map[string]*api.Target{
		"//app": {"hw_smoke": voidTest},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := RunAllTestsWithOptions(t.Context(), &BuildResult{
		Graph: g,
		Layouts: map[string]*build.PackageLayout{
			"//app": {Platform: api.Platform{OS: runtime.GOOS}, Ready: true},
		},
	}, TestRunOptions{})
	if err != nil {
		t.Fatalf("RunAllTestsWithOptions skipped void test: %v", err)
	}
	if len(res) != 1 || !res[0].NotRun || res[0].SkipReason != "no board" {
		t.Fatalf("unexpected skipped void test result: %+v", res)
	}
}
