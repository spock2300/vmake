package pipeline

import (
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/resolver"
)

func TestBuildConfigBuildAxes(t *testing.T) {
	for _, test := range []struct {
		name    string
		global  map[string]any
		want    api.BuildAxes
		wantKey string
	}{
		{
			name:    "default axes",
			want:    api.BuildAxes{Optimization: "0", DebugInfo: true, Assertions: true},
			wantKey: "opt=0;dbg=on;assert=on",
		},
		{
			name:    "optimized build with debug info",
			global:  map[string]any{api.OptimizationOptionName: "2"},
			want:    api.BuildAxes{Optimization: "2", DebugInfo: true, Assertions: true},
			wantKey: "opt=2;dbg=on;assert=on",
		},
		{
			name: "release axes",
			global: map[string]any{
				api.OptimizationOptionName: "2",
				api.DebugInfoOptionName:    "off",
				api.AssertionsOptionName:   "off",
			},
			want:    api.BuildAxes{Optimization: "2"},
			wantKey: "opt=2;dbg=off;assert=off",
		},
		{
			name:    "size build keeps assertions",
			global:  map[string]any{api.OptimizationOptionName: "s", api.DebugInfoOptionName: "off"},
			want:    api.BuildAxes{Optimization: "s", Assertions: true},
			wantKey: "opt=s;dbg=off;assert=on",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := &RuntimeContext{
				Config: emptyConfig(),
				DepGraph: &resolver.Graph{Packages: map[string]*resolver.PackageNode{
					"app": localNode("app"),
				}},
			}
			for name, value := range test.global {
				ctx.Config.Global.Options[name] = value
			}
			var err error
			ctx.facts().globalOptions, err = api.MergeGlobalOptions(nil, []string{"host"})
			if err != nil {
				t.Fatal(err)
			}
			tc := testToolchain()
			tc.Name = "host"

			cfg := makeBuildConfig(evaluateForPackages(ctx, nil), tc, tc.Name)
			if cfg.Axes != test.want {
				t.Errorf("axes = %+v, want %+v", cfg.Axes, test.want)
			}
			if got := cfg.axesKey(); got != test.wantKey {
				t.Errorf("axes key = %q, want %q", got, test.wantKey)
			}
		})
	}
}
