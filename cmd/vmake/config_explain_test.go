package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/config"
)

func TestConfigExplainChecksAlternativesIndependently(t *testing.T) {
	dir, state := canonicalTempDir(t), canonicalTempDir(t)
	writeCLIFiles(t, dir, map[string]string{
		"vmake.json":           `{"roots":["//app"]}`,
		"configs/default.json": `{"version":"1","roots":["//app"]}`,
		"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package){
 p.OnConfig(func(c *api.ConfigContext){
  c.Option("wifi").SetDefault(false)
  c.Option("lan").SetDefault(false)
 })
 p.AddRequiresIf(api.Enabled("wifi"),"//dep").AddRequiresIf(api.Enabled("lan"),"//dep")
 p.OnBuild(func(c *api.BuildContext){
  if c.Bool("wifi") { panic("wifi unavailable") }
  c.Target("app").SetKind(api.TargetVoid)
 })
}`,
		"dep/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package){}`,
	})
	out, stderr, code := runCLI(t, dir, state, nil, "config", "explain", "//dep", "--goal", "active", "--check", "--json")
	var doc explainDocument
	if err := json.Unmarshal([]byte(out), &doc); err != nil || code != 0 || len(doc.Units) != 1 {
		t.Fatalf("%d: %v %s %s", code, err, stderr, out)
	}
	a := doc.Units[0].Analysis
	if a == nil || a.Status != "suggestions" || len(a.Suggestions) != 2 || a.Suggestions[0].Check != "failed" || !strings.Contains(a.Suggestions[0].Blocked, "wifi unavailable") || a.Suggestions[1].Check != "passed" {
		t.Fatal(out)
	}
}

func TestConfigExplain(t *testing.T) {
	dir, state := canonicalTempDir(t), canonicalTempDir(t)
	files := map[string]string{
		"vmake.json": `{"roots":["//app"]}`,
		"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package){
 p.OnConfig(func(c *api.ConfigContext){c.Option("feature").SetDefault(false);c.Option("broken").SetDefault(false)})
 p.AddRequiresIf(api.Enabled("feature"),"//dep")
 p.OnBuild(func(c *api.BuildContext){if c.Bool("broken"){panic("strict failure")}; c.Target("app").SetKind(api.TargetVoid)})
}`,
		"dep/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package){p.OnBuild(func(c *api.BuildContext){c.Target("dep").SetKind(api.TargetVoid)})}`,
		"configs/default.json": `{"version":"1","roots":["//app"]}`,
		"configs/pair.json":    `{"version":"1","units":{"one":{"roots":["//app"]},"two":{"roots":["//app"],"entries":{"//app":{"options":{"feature":true}}}}}}`,
	}
	writeCLIFiles(t, dir, files)
	run := func(want int, args ...string) string {
		t.Helper()
		out, stderr, code := runCLI(t, dir, state, nil, append([]string{"config", "explain"}, args...)...)
		if code != want || want != 0 && (stderr == "" || out != "") {
			t.Fatalf("%v exit %d, want %d: stdout=%q stderr=%q", args, code, want, out, stderr)
		}
		return out
	}
	type unit struct {
		config.Explanation
		Analysis *config.Analysis `json:"analysis"`
	}
	read := func(args ...string) []unit {
		t.Helper()
		raw := run(0, append(args, "--json")...)
		var d struct {
			Schema int    `json:"schemaVersion"`
			Units  []unit `json:"units"`
		}
		if err := json.Unmarshal([]byte(raw), &d); err != nil || d.Schema != 1 || len(d.Units) == 0 {
			t.Fatalf("%v: %v %s", args, err, raw)
		}
		return d.Units
	}
	e := read("//dep")[0]
	if e.Active || e.Analysis != nil || len(e.Incoming) != 1 || e.Incoming[0].Conditions[0].Option != "feature" {
		t.Fatal(e)
	}
	text := run(0, "//dep", "--goal", "active")
	for _, part := range []string{"inactive", "//app:feature", "false", "true", "unchecked"} {
		if !strings.Contains(text, part) {
			t.Error(text)
		}
	}
	a := read("//dep", "--goal", "active", "--check")[0].Analysis
	if a == nil || a.Status != "suggestions" || a.Trials != 1 || len(a.Suggestions) != 1 || a.Suggestions[0].Check != "passed" {
		t.Fatalf("%+v", a)
	}
	a = read("//dep", "--goal", "active", "-s", "//app:broken=true", "--check")[0].Analysis
	if a.Status != "blocked" || a.Suggestions[0].Check != "failed" || !strings.Contains(a.Suggestions[0].Blocked, "strict failure") {
		t.Fatal(a)
	}
	if out := run(0, "//dep", "--check", "-s", "//app:broken=true"); !strings.Contains(out, "strict failure") {
		t.Fatal(out)
	}
	e = read("//dep", "-s", "//app:feature=true", "--goal", "active")[0]
	if !e.Active || e.Analysis.Status != "satisfied" || e.Analysis.Trials != 0 || len(e.Path) != 2 {
		t.Fatal(e)
	}
	if a := read("//app", "--goal", "inactive")[0].Analysis; a.Status != "manual" {
		t.Fatal(a)
	}
	both := read("//dep", "-c", "pair")
	if len(both) != 2 || both[0].Active || !both[1].Active || both[0].OtherUnits[0] != "two" {
		t.Fatal(both)
	}
	e = read("@one://dep", "-c", "pair", "-s", "@one://app:feature=true")[0]
	if !e.Active || e.Unit != "one" {
		t.Fatal(e)
	}
	if cur := e.Incoming[0].Conditions[0].Current; cur == nil || cur.Provenance != config.ProvenanceOverride {
		t.Fatalf("unit-prefixed -s provenance = %+v, want %q", cur, config.ProvenanceOverride)
	}
	broadcast := read("//dep", "-c", "pair", "-s", "//app:feature=true")
	if len(broadcast) != 2 || !broadcast[0].Active || !broadcast[1].Active {
		t.Fatalf("broadcast -s units = %+v, want both active", broadcast)
	}
	for _, bu := range broadcast {
		if cur := bu.Incoming[0].Conditions[0].Current; cur == nil || cur.Provenance != config.ProvenanceOverride {
			t.Fatalf("unit %s broadcast -s provenance = %+v, want %q", bu.Unit, cur, config.ProvenanceOverride)
		}
	}
	e = read("//dep", "-c", "pair", "--unit", "two", "--goal", "inactive", "--check")[0]
	if e.Unit != "two" || e.Analysis.Suggestions[0].Check != "passed" {
		t.Fatal(e)
	}
	for _, args := range [][]string{nil, {"//dep", "--apply"}, {"//dep", "--goal", "other"}, {"//dep", "--unit", "one"}, {"@bad"}, {"//dep", "-s", "bad"}, {"//dep", "-s", "//app:bad=y"}, {"//dep", "-c", "pair", "--goal", "active"}, {"@one://dep", "-c", "pair", "--unit", "two"}} {
		run(2, args...)
	}
	for _, args := range [][]string{{"//missing"}, {"//dep", "-c", "pair", "--unit", "missing"}} {
		run(1, append(args, "--json")...)
	}
	for path, want := range files {
		b, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil || string(b) != want {
			t.Errorf("%s changed: %s %v", path, b, err)
		}
	}
	for _, path := range []string{".gitignore", ".vmake/vmake.lock", ".vmake/local.json", "build", "install"} {
		if _, err := os.Stat(filepath.Join(dir, path)); !os.IsNotExist(err) {
			t.Errorf("unexpected %s: %v", path, err)
		}
	}
}
