package externalplan

import (
	"reflect"
	"strings"
	"testing"
)

func boolPtr(v bool) *bool { return &v }

func TestResolveExpandsFieldScopedTokens(t *testing.T) {
	plan := &Plan{
		SchemaVersion: SchemaVersion,
		Producer:      Producer{ID: "gen"},
		Targets: []Target{
			{
				Name:           "source",
				Kind:           "binary",
				Sources:        []string{"{source}/main.c"},
				Includes:       []string{"{plan}/inc"},
				PublicIncludes: []string{"{build}/pub"},
				Inputs:         []string{"{plan}/target.txt"},
				Outputs:        []string{"{build}/target.out"},
			},
			{
				Name: "artifact",
				Kind: "void",
				Actions: []Action{{
					Name:    "copy",
					Command: []string{"sh", "{source}/run.sh", "{input:0}", "{input:1}", "{output:0}", "{output}", "{output:1}", "${HOME}"},
					Env:     map[string]string{"IN": "{input:1}", "OUT": "{output:1}"},
					Inputs:  []string{"{plan}/in0.txt", "{input:0}.meta"},
					Outputs: []string{"{build}/out0.txt", "{output:0}.data"},
				}},
			},
		},
	}
	paths := Paths{PlanDir: "/plan", SourceDir: "/src", BuildDir: "$builddir", BuildDirReady: true}
	resolved, err := plan.Resolve(paths)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	target := resolved.Targets[0]
	if got, want := target.Sources, []string{"/src/main.c"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("sources = %v, want %v", got, want)
	}
	if got, want := target.Includes, []string{"/plan/inc"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("includes = %v, want %v", got, want)
	}
	if got, want := target.PublicIncludes, []string{"$builddir/pub"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("publicIncludes = %v, want %v", got, want)
	}
	if got, want := target.Inputs, []string{"/plan/target.txt"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("target inputs = %v, want %v", got, want)
	}
	if got, want := target.Outputs, []string{"$builddir/target.out"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("target outputs = %v, want %v", got, want)
	}
	artifact := resolved.Targets[1]
	action := artifact.Actions[0]
	if got, want := action.Inputs, []string{"/plan/in0.txt", "/plan/in0.txt.meta"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("action inputs = %v, want %v", got, want)
	}
	if got, want := action.Outputs, []string{"$builddir/out0.txt", "$builddir/out0.txt.data"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("action outputs = %v, want %v", got, want)
	}
	wantCommand := []string{"sh", "/src/run.sh", "/plan/in0.txt", "/plan/in0.txt.meta", "$builddir/out0.txt", "$builddir/out0.txt", "$builddir/out0.txt.data", "${HOME}"}
	if !reflect.DeepEqual(action.Command, wantCommand) {
		t.Fatalf("command = %v, want %v", action.Command, wantCommand)
	}
	if action.Env["IN"] != "/plan/in0.txt.meta" || action.Env["OUT"] != "$builddir/out0.txt.data" {
		t.Fatalf("env = %v", action.Env)
	}
	if got, want := artifact.Inputs, []string{"/plan/in0.txt", "/plan/in0.txt.meta"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("artifact inputs = %v, want %v", got, want)
	}
	if got, want := artifact.Outputs, []string{"$builddir/out0.txt", "$builddir/out0.txt.data"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("artifact outputs = %v, want %v", got, want)
	}
	if !action.IsCacheable() {
		t.Fatal("nil Cacheable should default to cacheable")
	}
	if (Action{Cacheable: boolPtr(false)}).IsCacheable() {
		t.Fatal("Cacheable:false reported cacheable")
	}
}

func TestParseRejectsTokenViolations(t *testing.T) {
	cases := []struct {
		name string
		plan string
		want string
	}{
		{
			name: "unknown token",
			plan: `{"schemaVersion":1,"producer":{"id":"p"},"targets":[{"name":"t","kind":"void","sources":["{souce}/x.c"]}]}`,
			want: "unknown token {souce}",
		},
		{
			name: "output token in target path field",
			plan: `{"schemaVersion":1,"producer":{"id":"p"},"targets":[{"name":"t","kind":"void","sources":["{output}"]}]}`,
			want: "not allowed",
		},
		{
			name: "input token in target path field",
			plan: `{"schemaVersion":1,"producer":{"id":"p"},"targets":[{"name":"t","kind":"void","inputs":["{input:0}"]}]}`,
			want: "not allowed",
		},
		{
			name: "input index out of range",
			plan: `{"schemaVersion":1,"producer":{"id":"p"},"targets":[{"name":"t","kind":"void","actions":[{"command":["x","{input:1}"],"inputs":["a"],"outputs":["b"]}]}]}`,
			want: "references input 1",
		},
		{
			name: "output index out of range",
			plan: `{"schemaVersion":1,"producer":{"id":"p"},"targets":[{"name":"t","kind":"void","actions":[{"command":["x"],"env":{"O":"{output:1}"},"outputs":["b"]}]}]}`,
			want: "references output 1",
		},
		{
			name: "bare input token",
			plan: `{"schemaVersion":1,"producer":{"id":"p"},"targets":[{"name":"t","kind":"void","actions":[{"command":["x","{input}"],"outputs":["b"]}]}]}`,
			want: "requires an index",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.plan))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Parse error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestResolveRejectsCircularActionTokens(t *testing.T) {
	plan := &Plan{
		SchemaVersion: SchemaVersion,
		Producer:      Producer{ID: "p"},
		Targets: []Target{{
			Name: "t",
			Kind: "void",
			Actions: []Action{{
				Name:    "cycle",
				Command: []string{"true"},
				Inputs:  []string{"{output:0}"},
				Outputs: []string{"{input:0}"},
			}},
		}},
	}
	_, err := plan.Resolve(Paths{PlanDir: "/plan", SourceDir: "/src", BuildDir: "/build"})
	if err == nil || !strings.Contains(err.Error(), "circular token reference") {
		t.Fatalf("Resolve error = %v, want circular token reference", err)
	}
}

func TestResolveRejectsInvalidActionPaths(t *testing.T) {
	for _, tc := range []struct{ name, arg, build, second, want string }{
		{"negative input", "{input:-1}", "/build", "", "input:-1"},
		{"negative output", "{output:-1}", "/build", "", "output:-1"},
		{"relative output without build", "x", "", "", "build directory"},
		{"overlap", "x", "/build", "{build}/a/../out", "duplicate action output"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			actions := []Action{{Command: []string{"tool", tc.arg}, Outputs: []string{"out"}}}
			if tc.second != "" {
				actions = append(actions, Action{Command: []string{"other"}, Outputs: []string{tc.second}})
			}
			p := Plan{SchemaVersion: SchemaVersion, Producer: Producer{ID: "p"}, Targets: []Target{{Name: "t", Kind: "void", Actions: actions}}}
			if _, err := p.Resolve(Paths{PlanDir: "/plan", BuildDir: tc.build}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

func TestResolveActionWorkDir(t *testing.T) {
	for _, tc := range []struct {
		name     string
		workDir  string
		ready    bool
		buildDir string
		want     string
	}{
		{"default build ready", "", true, "/build", "/build"},
		{"explicit build", "build", true, "/build", "/build"},
		{"source", "source", true, "/build", "/src"},
		{"default unavailable build falls back to source", "", false, "$builddir", "/src"},
		{"explicit build unavailable falls back to source", "build", false, "$builddir", "/src"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := &Plan{
				SchemaVersion: SchemaVersion,
				Producer:      Producer{ID: "p"},
				Targets: []Target{{
					Name: "t",
					Kind: "void",
					Actions: []Action{{
						Name:    "a",
						Command: []string{"true"},
						WorkDir: tc.workDir,
						Outputs: []string{"{build}/out"},
					}},
				}},
			}
			resolved, err := plan.Resolve(Paths{PlanDir: "/plan", SourceDir: "/src", BuildDir: tc.buildDir, BuildDirReady: tc.ready})
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if got := resolved.Targets[0].Actions[0].WorkDir; got != tc.want {
				t.Fatalf("WorkDir = %q, want %q", got, tc.want)
			}
		})
	}
}
