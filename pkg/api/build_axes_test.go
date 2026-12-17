package api

import (
	"reflect"
	"testing"
)

func TestResolveBuildAxes(t *testing.T) {
	for _, test := range []struct {
		name    string
		values  map[string]any
		want    BuildAxes
		cflags  []string
		defines []string
	}{
		{
			name:   "built-in defaults are an unoptimized debug build",
			want:   BuildAxes{Optimization: "0", DebugInfo: true, Assertions: true},
			cflags: []string{"-O0", "-g"},
		},
		{
			name:   "optimized release build",
			values: map[string]any{OptimizationOptionName: "2", DebugInfoOptionName: axisOff, AssertionsOptionName: axisOff},
			want:   BuildAxes{Optimization: "2"},
			cflags: []string{"-O2"}, defines: []string{"NDEBUG"},
		},
		{
			name:   "optimized build with debug info",
			values: map[string]any{OptimizationOptionName: "2", AssertionsOptionName: axisOff},
			want:   BuildAxes{Optimization: "2", DebugInfo: true},
			cflags: []string{"-O2", "-g"}, defines: []string{"NDEBUG"},
		},
		{
			name:   "size build keeps assertions",
			values: map[string]any{OptimizationOptionName: optSize, DebugInfoOptionName: axisOff, AssertionsOptionName: axisOn},
			want:   BuildAxes{Optimization: optSize, Assertions: true},
			cflags: []string{"-Os"},
		},
		{
			name:   "empty values keep the defaults",
			values: map[string]any{OptimizationOptionName: "", DebugInfoOptionName: "", AssertionsOptionName: ""},
			want:   BuildAxes{Optimization: "0", DebugInfo: true, Assertions: true},
			cflags: []string{"-O0", "-g"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			axes := ResolveBuildAxes(test.values)
			if axes != test.want {
				t.Fatalf("axes = %+v, want %+v", axes, test.want)
			}
			cflags, defines := BuildAxesFlags(axes)
			if !reflect.DeepEqual(cflags, test.cflags) {
				t.Errorf("cflags = %v, want %v", cflags, test.cflags)
			}
			if !reflect.DeepEqual(defines, test.defines) {
				t.Errorf("defines = %v, want %v", defines, test.defines)
			}
		})
	}
}

func TestBuildAxesCMakeBuildType(t *testing.T) {
	for _, test := range []struct {
		name string
		axes BuildAxes
		want string
	}{
		{name: "default debug build", axes: ResolveBuildAxes(nil), want: "Debug"},
		{name: "release", axes: BuildAxes{Optimization: "2"}, want: "Release"},
		{name: "size", axes: BuildAxes{Optimization: optSize}, want: "MinSizeRel"},
		{name: "release with debug info", axes: BuildAxes{Optimization: "2", DebugInfo: true}, want: "RelWithDebInfo"},
		{name: "size with debug info", axes: BuildAxes{Optimization: optSize, DebugInfo: true}, want: "RelWithDebInfo"},
		{name: "unoptimized without debug info", axes: BuildAxes{Optimization: "0", Assertions: true}, want: "Release"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := BuildAxesCMakeBuildType(test.axes); got != test.want {
				t.Errorf("build type = %q, want %q", got, test.want)
			}
		})
	}
}

func TestBuildAxesKeySignature(t *testing.T) {
	for _, test := range []struct {
		name   string
		axes   BuildAxes
		values map[string]any
		want   string
	}{
		{
			name:   "defaults",
			values: map[string]any{},
			want:   "opt=0;dbg=on;assert=on",
		},
		{
			name:   "release",
			values: map[string]any{OptimizationOptionName: "2", DebugInfoOptionName: axisOff, AssertionsOptionName: axisOff},
			want:   "opt=2;dbg=off;assert=off",
		},
		{
			name:   "optimized debug",
			values: map[string]any{OptimizationOptionName: "2"},
			want:   "opt=2;dbg=on;assert=on",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			axes := test.axes
			if test.values != nil {
				axes = ResolveBuildAxes(test.values)
			}
			if got := BuildAxesKeySignature(axes); got != test.want {
				t.Errorf("signature = %q, want %q", got, test.want)
			}
		})
	}

	distinct := []BuildAxes{
		ResolveBuildAxes(nil),
		ResolveBuildAxes(map[string]any{OptimizationOptionName: "2"}),
		ResolveBuildAxes(map[string]any{OptimizationOptionName: "2", AssertionsOptionName: axisOff}),
	}
	seen := make(map[string]bool, len(distinct))
	for _, axes := range distinct {
		signature := BuildAxesKeySignature(axes)
		if seen[signature] {
			t.Errorf("duplicate signature %q for axes %+v", signature, axes)
		}
		seen[signature] = true
	}
}

func TestBuiltInModeAxisOptions(t *testing.T) {
	for _, test := range []struct {
		name   string
		def    string
		values []string
	}{
		{name: OptimizationOptionName, def: "0", values: []string{"0", "1", "2", "3", optSize}},
		{name: DebugInfoOptionName, def: axisOn, values: []string{axisOn, axisOff}},
		{name: AssertionsOptionName, def: axisOn, values: []string{axisOn, axisOff}},
	} {
		opt := BuiltInGlobalOptions[test.name]
		if opt == nil {
			t.Fatalf("%s option missing", test.name)
		}
		if opt.Type() != OptionChoice {
			t.Errorf("%s type = %v, want choice", test.name, opt.Type())
		}
		if opt.Default() != test.def {
			t.Errorf("%s default = %v, want %v", test.name, opt.Default(), test.def)
		}
		if !reflect.DeepEqual(opt.Values(), test.values) {
			t.Errorf("%s values = %v, want %v", test.name, opt.Values(), test.values)
		}
		if !opt.IsGlobal() {
			t.Errorf("%s is not a global option", test.name)
		}
	}
	if len(BuiltInGlobalOptions) != 3 {
		t.Errorf("built-in global options = %d, want the 3 mode axes only", len(BuiltInGlobalOptions))
	}
	if _, ok := BuiltInGlobalOptions["mode"]; ok {
		t.Error("mode is still a built-in option")
	}
}
