package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func strictConfigProject(t *testing.T, data string) (string, string) {
	t.Helper()
	root, home := canonicalTempDir(t), canonicalTempDir(t)
	state := filepath.Join(home, ".vmake")
	t.Setenv("HOME", home)
	t.Setenv("VMAKE_HOME", state)
	t.Setenv("VMAKE_CACHE", filepath.Join(home, "cache"))
	writeCLIFiles(t, root, map[string]string{
		"configs/default.json": data,
		"vmake.json":           `{"roots":["//app","//boot"]}`,
		"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		c.Option("wifi").SetDefault(false)
		c.GlobalOption("board").SetDefault("revA").SetValues("revA", "revB", "revC")
	})
	p.AddRequiresIf(api.Enabled("wifi"), "//radio")
	p.OnBuild(func(c *api.BuildContext) { c.Target("app").SetKind(api.TargetVoid) })
}`,
		"boot/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) { c.Target("boot").SetKind(api.TargetVoid) })
}`,
		"radio/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.Option("band").SetDefault("5G") })
}`,
	})
	return root, state
}

func TestConfigStrictDiagnosticsAcrossCommands(t *testing.T) {
	leaksValue := func(text string) bool {
		text = strings.ToLower(text)
		return strings.Contains(text, "private-value") || strings.Contains(text, "private.value") || strings.Contains(text, "private_value")
	}
	for _, tc := range []struct{ name, data, want string }{
		{"bad field", `{"entires":"private-value"}`, `unknown top-level field "entires"`},
		{"bad entry", `{"entries":{"//app":{"preset":"private-value"}}}`, `entry "//app": unknown field "preset"`},
		{"package", `{"entries":{"//app":{"options":{"wfi":"private-value"}}}}`, "entries.//app.options.wfi: unknown option (available: wifi)"},
		{"global", `{"global":{"options":{"borad":"private-value"}}}`, "global.options.borad: unknown global option (available: assertions, board, debug_info, optimization"},
		{"misplaced global", `{"entries":{"//app":{"options":{"board":"private-value"}}}}`, "entries.//app.options.board: option is global"},
		{"toolchain", `{"global":{"options":{"toolchain":"private-value"}}}`, "global.options.toolchain: set global.toolchain"},
		{"bad type", `{"entries":{"//app":{"options":{"wifi":"private-value"}}}}`, "entries.//app.options.wifi: expected bool value"},
		{"bad choice", `{"global":{"options":{"optimization":"private-value"}}}`, "global.options.optimization: invalid choice"},
		{"exported choice", `{"global":{"options":{"board":"private.value"}}}`, "global.options.board: invalid choice (available: revA, revB, revC)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := strictConfigProject(t, tc.data)
			for _, args := range [][]string{{"build"}, {"inspect"}, {"inspect", "--no-targets"}, {"config", "check", "--all"}} {
				out, stderr, code := runCLI(t, root, state, nil, args...)
				text := out + stderr
				if args[0] == "inspect" {
					var doc struct {
						Diagnostics []struct{ Message string } `json:"diagnostics"`
					}
					if err := json.Unmarshal([]byte(out), &doc); err != nil || len(doc.Diagnostics) == 0 {
						t.Errorf("%v: missing inspect diagnostic: %v (exit %d)", args, err, code)
						continue
					}
					text = doc.Diagnostics[0].Message
				}
				if code != 1 || !strings.Contains(text, tc.want) || leaksValue(out+stderr) {
					t.Errorf("%v exit %d: want %q without value, got %s", args, code, tc.want, text)
				}
				if args[0] == "build" {
					report, err := os.ReadFile(filepath.Join(root, "build", "vmake-build.json"))
					if err != nil || leaksValue(string(report)) {
						t.Errorf("expected a redacted failure report: %v", err)
					}
				}
			}
		})
	}
}

func TestConfigStrictRedactsInvalidOverrides(t *testing.T) {
	root, state := strictConfigProject(t, `{}`)
	for _, tc := range []struct{ key, want string }{
		{"board", "invalid choice (available: revA, revB, revC)"},
		{"//app:wifi", "invalid bool value"},
	} {
		for _, cmd := range []string{"build", "inspect"} {
			out, stderr, code := runCLI(t, root, state, nil, cmd, "-s", tc.key+"=private.value")
			if code != 1 || !strings.Contains(stderr, tc.key+": "+tc.want) || strings.Contains(strings.ToLower(out+stderr), "private.value") {
				t.Errorf("%s %s: expected redacted diagnostic, got exit %d: %s", cmd, tc.key, code, stderr)
			}
		}
	}
}

func TestConfigStrictRetiredSharedAndUnitSelection(t *testing.T) {
	const valid = `{
		"version":"1",
		"units":{
			"app":{"roots":["//app"],"global":{"options":{"board":"revB"}},"entries":{"//app":{"options":{"wifi":false}}}},
			"boot":{"roots":["//boot"]}
		}
	}`
	const withInactiveRadioTypo = `{
		"version":"1",
		"units":{
			"app":{"roots":["//app"],"global":{"options":{"board":"revB"}},"entries":{"//app":{"options":{"wifi":false}},"//radio":{"options":{"bnd":true}}}},
			"boot":{"roots":["//boot"]}
		}
	}`
	root, state := strictConfigProject(t, valid)
	run := func(want string, args ...string) {
		t.Helper()
		out, stderr, code := runCLI(t, root, state, nil, args...)
		if (want == "" && code != 0) || (want != "" && (code != 1 || !strings.Contains(out+stderr, want))) {
			t.Fatalf("%v: expected %q, got exit %d: %s%s", args, want, code, out, stderr)
		}
	}
	run("", "build")
	run("", "inspect", "--no-targets")
	run("", "config", "check", "--all")
	run(`unit name "shared" is reserved`, "build", "-s", "@shared://app:wifi=true")
	path := filepath.Join(root, "configs", "default.json")
	writeExtensionFile(t, path, withInactiveRadioTypo)
	run("", "build")
	run("", "inspect", "--no-targets")
	run("entries.//radio.options.bnd: unknown option", "build", "-s", "@app://app:wifi=true")
	writeExtensionFile(t, path, `{"version":"1","shared":{"entries":{}},"units":{"app":{"roots":["//app"]},"boot":{"roots":["//boot"]}}}`)
	run(`unknown top-level field "shared"`, "build")
	run(`unknown top-level field "shared"`, "inspect", "--no-targets")
	run(`unknown top-level field "shared"`, "config", "check", "--all")
	writeExtensionFile(t, path, strings.Replace(valid, `"board"`, `"borad"`, 1))
	run("global.options.borad: unknown global option", "build")
	run("global.options.borad: unknown global option", "inspect", "--no-targets")
	run("global.options.borad: unknown global option", "config", "check", "--all")
	writeExtensionFile(t, path, strings.Replace(valid, `"wifi"`, `"wfi"`, 1))
	for _, args := range [][]string{{"build"}, {"inspect"}, {"inspect", "--no-targets"}} {
		run("", append(args, "--unit", "boot")...)
		run("entries.//app.options.wfi: unknown option", append(args, "--unit", "app")...)
	}
	run("entries.//app.options.wfi: unknown option", "config", "check", "--all")
	writeExtensionFile(t, path, strings.Replace(valid, `"boot":{"roots":["//boot"]}`, `"boot":{"roots":["//boot"],"global":{"options":{"board":"revB"}}}`, 1))
	run("global.options.board: unknown global option", "build", "--unit", "boot")
	run("", "build", "--unit", "app")
}

func TestConfigStrictGlobalOverridesRespectUnitScope(t *testing.T) {
	const units = `"units":{"app":{"roots":["//app"]},"boot":{"roots":["//boot"]}}`
	root, state := strictConfigProject(t, `{`+units+`}`)
	commands := [][]string{{"build"}, {"inspect"}, {"inspect", "--no-targets"}}
	for _, args := range commands {
		out, stderr, code := runCLI(t, root, state, nil, append(args, "-s", "board=revC")...)
		if code != 0 {
			t.Errorf("%v: broadcast failed: %s", args, stderr)
			continue
		}
		if args[0] == "inspect" {
			doc := decodeInspectEnvelope(t, out)
			if doc.Data == nil || len(doc.Data.Units) != 2 {
				t.Fatalf("%v: invalid inspection: %s", args, out)
			}
			for _, u := range doc.Data.Units {
				board, ok := u.Global["board"]
				if (u.Name == "app" && board != "revC") || (u.Name == "boot" && ok) {
					t.Errorf("%v: %s globals = %v", args, u.Name, u.Global)
				}
			}
		}
	}
	for _, args := range commands {
		out, stderr, code := runCLI(t, root, state, nil, append(args, "-s", "@boot:board=revC")...)
		if code != 1 || !strings.Contains(out+stderr, "global.options.board: unknown global option (available:") || !strings.Contains(out+stderr, "boot") {
			t.Errorf("%v: explicit override escaped validation (exit %d): %s", args, code, stderr)
		}
	}
}

func TestConfigStrictCheckAggregatesUnitIssues(t *testing.T) {
	root, state := strictConfigProject(t, `{"units":{
		"boot":{"roots":["//boot"],"entries":{"//boot":{"options":{"unused":true}}}},
		"app":{"roots":["//app"],"entries":{"//app":{"options":{"ztypo":true,"atypo":true}},"//radio":{"options":{"band":"2G"}}}}
	}}`)
	out, stderr, code := runCLI(t, root, state, nil, "config", "check", "--all")
	if code != 1 {
		t.Fatalf("config check exit %d: %s%s", code, out, stderr)
	}
	text := out + stderr
	last := -1
	for _, want := range []string{
		"unit app: entries.//app.options.atypo: unknown option (available: wifi)",
		"unit app: entries.//app.options.ztypo: unknown option (available: wifi)",
		"unit app: entries.//radio: package is not reachable from unit root",
		"unit boot: entries.//boot.options.unused: unknown option (package declares no options)",
	} {
		pos := strings.Index(text, want)
		if pos <= last || strings.Count(text, want) != 1 {
			t.Fatalf("expected %q once in unit and option order, got %s", want, text)
		}
		last = pos
	}
}

func TestConfigStrictChecksRequiredUpstreamUnit(t *testing.T) {
	root, state := strictConfigProject(t, `{"units":{"app":{"roots":["//app"]},"boot":{"roots":["//boot"],"global":{"options":{"typo":true}}}}}`)
	writeExtensionFile(t, filepath.Join(root, "app", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("app").SetKind(api.TargetVoid).UseTargetOutput("@boot://boot:boot", "image")
	})
}`)
	writeExtensionFile(t, filepath.Join(root, "boot", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("boot").SetKind(api.TargetVoid).AddNamedOutput("image", c.BuildPath("boot.bin"))
	})
}`)
	for _, cmd := range []string{"build", "inspect"} {
		out, stderr, code := runCLI(t, root, state, nil, cmd, "--unit", "app")
		const want = `unit "boot": global.options.typo: unknown global option`
		if code != 1 || !strings.Contains(stderr, want) {
			t.Errorf("%s missed upstream config error (exit %d): %s%s", cmd, code, out, stderr)
		}
		if cmd == "inspect" {
			doc := decodeInspectEnvelope(t, out)
			if doc.Status != "error" || len(doc.Diagnostics) != 1 || doc.Diagnostics[0].Severity != "error" || !strings.Contains(doc.Diagnostics[0].Message, want) {
				t.Errorf("expected one fatal upstream diagnostic: %s", out)
			}
		}
	}
}

func TestConfigStrictOptionalOutputChecksOnlyActiveUnits(t *testing.T) {
	root, state := strictConfigProject(t, `{"units":{
		"cons":{"roots":["//app"]},
		"prod":{"roots":["//boot"],"entries":{"//boot":{"options":{"typo":"private-value"}}}}
	}}`)
	writeExtensionFile(t, filepath.Join(root, "app", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("app").SetKind(api.TargetVoid).UseOptionalTargetOutput("@prod://boot:boot", "image")
	})
}`)
	writeExtensionFile(t, filepath.Join(root, "boot", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.Option("publish").SetDefault(false) })
	p.OnBuild(func(c *api.BuildContext) {
		t := c.Target("boot").SetKind(api.TargetVoid)
		if c.Bool("publish") {
			t.AddNamedOutput("image", c.BuildPath("boot.bin"))
		}
	})
}`)
	for _, args := range [][]string{{"build", "--unit", "cons"}, {"inspect", "--unit", "cons"}, {"inspect", "--unit", "cons", "--no-targets", "-s", "@prod://boot:publish=true"}} {
		out, stderr, code := runCLI(t, root, state, nil, args...)
		if code != 0 {
			t.Errorf("%v: unused producer rejected: %s", args, stderr)
			continue
		}
		if args[0] == "inspect" {
			doc := decodeInspectEnvelope(t, out)
			if doc.Data == nil || len(doc.Data.Units) != 1 || doc.Data.Units[0].Name != "cons" || len(doc.Data.Units[0].DependsOn) > 0 || len(doc.Diagnostics) != 0 {
				t.Errorf("%v: producer leaked into inspection: %s", args, out)
			}
		}
	}
	const want = `unit "prod": entries.//boot.options.typo: unknown option (available: publish)`
	for _, cmd := range []string{"build", "inspect"} {
		for _, flags := range [][]string{nil, {"--unit", "prod"}, {"--unit", "cons", "-s", "@prod://boot:publish=true"}} {
			args := append([]string{cmd}, flags...)
			out, stderr, code := runCLI(t, root, state, nil, args...)
			if code != 1 || !strings.Contains(stderr, want) || strings.Contains(out+stderr, "private-value") {
				t.Errorf("%v: expected producer error, got exit %d: %s", args, code, stderr)
			}
			if cmd == "inspect" {
				doc := decodeInspectEnvelope(t, out)
				if doc.Status != "error" || doc.Data != nil || len(doc.Diagnostics) != 1 || doc.Diagnostics[0].Severity != "error" || !strings.Contains(doc.Diagnostics[0].Message, want) {
					t.Errorf("%v: expected one fatal diagnostic: %s", args, out)
				}
			}
		}
	}
}

func TestConfigStrictChecksAfterFilteringAndAllowsRepair(t *testing.T) {
	const data = `{"version":"1","roots":["//app"],"entries":{"//radio":{"options":{"bnd":"private-value"}}}}`
	root, state := strictConfigProject(t, data)
	for _, args := range [][]string{{"build"}, {"inspect", "--no-targets"}} {
		if out, stderr, code := runCLI(t, root, state, nil, args...); code != 0 {
			t.Fatalf("%v inactive option blocked execution: %s%s", args, out, stderr)
		}
		out, stderr, code := runCLI(t, root, state, nil, append(args, "-s", "//app:wifi=true")...)
		if code != 1 || !strings.Contains(out+stderr, "entries.//radio.options.bnd: unknown option (available: band)") || strings.Contains(out+stderr, "private-value") {
			t.Errorf("%v: missing active option diagnostic (exit %d): %s%s", args, code, out, stderr)
		}
	}
	out, stderr, code := runCLI(t, root, state, nil, "config", "explain", "//radio", "--goal", "active", "--check", "--json")
	if code != 0 || !strings.Contains(out, "entries.//radio.options.bnd: unknown option") || !strings.Contains(out, `"blocked"`) || strings.Contains(out+stderr, "private-value") {
		t.Errorf("strict suggestion (exit %d): %s%s", code, out, stderr)
	}
	if got, err := os.ReadFile(filepath.Join(root, "configs", "default.json")); err != nil || string(got) != data {
		t.Fatal("temporary overrides or suggestion changed the file")
	}
	for _, args := range [][]string{{"config", "--unset", "//radio:bnd"}, {"build", "-s", "//app:wifi=true"}} {
		if out, stderr, code := runCLI(t, root, state, nil, args...); code != 0 {
			t.Fatalf("%v repair failed: %s%s", args, out, stderr)
		}
	}
}
