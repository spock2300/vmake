package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/pipeline"
)

func writeLayeredVisibilityProject(t *testing.T, root string, vmakeJSON string, extraAppBuild string) string {
	t.Helper()
	project := filepath.Join(root, "project")
	writeProjectFile(t, filepath.Join(project, "vmake.json"), vmakeJSON)
	writeProjectFile(t, filepath.Join(project, "app", "build.go"), `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.AddRequires("//core")
	`+extraAppBuild+`
	p.OnBuild(func(c *api.BuildContext) {
		t := c.Target("app").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error {
			return os.WriteFile("compiled_marker.txt", []byte("ran"), 0644)
		})
		t.AddDeps("//core:core")
	})
}`)
	writeProjectFile(t, filepath.Join(project, "core", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//hal")
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("core").SetKind(api.TargetVoid).AddDeps("//hal:hal").SetBuildFunc(func(*api.Package) error { return nil })
	})
}`)
	writeProjectFile(t, filepath.Join(project, "hal", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("hal").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error { return nil })
	})
}`)
	return project
}

func TestVisibilityEnforcementVsQuerySeparation(t *testing.T) {
	root := canonicalTempDir(t)
	state := canonicalTempDir(t)
	env := []string{"VMAKE_CACHE=" + canonicalTempDir(t), "VMAKE_TRUST_ALL=0"}

	// Transitive //app -> //core -> //hal is ALLOWED (no transitive closure check).
	// Direct //app -> //hal is DENIED by rule "app-layer".
	vmakeJSON := `{
  "roots": ["//app"],
  "visibility": {
    "default": "deny",
    "rules": [
      {"name": "app-layer", "from": ["//app"], "allow": ["//core"]},
      {"name": "core-layer", "from": ["//core"], "allow": ["//hal"]}
    ]
  }
}`

	t.Run("no_transitive_closure_allowed", func(t *testing.T) {
		project := writeLayeredVisibilityProject(t, canonicalTempDir(t), vmakeJSON, "")
		stdout, stderr, code := runCLI(t, project, state, env, "deps", "check", "--json")
		if code != 0 {
			t.Fatalf("expected clean layered graph, exit=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		_, stderr, code = runCLI(t, project, state, env, "config", "check")
		if code != 0 {
			t.Fatalf("config check failed on clean graph: exit=%d stderr=%s", code, stderr)
		}
	})

	t.Run("blocking_vs_query_on_violation", func(t *testing.T) {
		dir := canonicalTempDir(t)
		project := writeLayeredVisibilityProject(t, dir, vmakeJSON, `p.AddRequires("//hal")`)
		writeProjectFile(t, filepath.Join(project, "configs", "default.json"), `{"version":"1"}`)

		// 1. build fails BEFORE compile/install (marker file must NOT exist).
		out, stderr, code := runCLI(t, project, state, env, "build")
		if code == 0 || !strings.Contains(out+stderr, "VMAKE_E_VISIBILITY") {
			t.Fatalf("build should fail with VMAKE_E_VISIBILITY: exit=%d out=%s err=%s", code, out, stderr)
		}
		if _, err := os.Stat(filepath.Join(project, "app", "compiled_marker.txt")); err == nil {
			t.Fatal("build executed BuildFunc despite visibility violation")
		}

		// 2. rebuild fails BEFORE compile/install.
		out, stderr, code = runCLI(t, project, state, env, "rebuild")
		if code == 0 || !strings.Contains(out+stderr, "VMAKE_E_VISIBILITY") {
			t.Fatalf("rebuild should fail with VMAKE_E_VISIBILITY: exit=%d out=%s err=%s", code, out, stderr)
		}

		// 3. test fails BEFORE compile/run.
		out, stderr, code = runCLI(t, project, state, env, "test")
		if code == 0 || !strings.Contains(out+stderr, "VMAKE_E_VISIBILITY") {
			t.Fatalf("test should fail with VMAKE_E_VISIBILITY: exit=%d out=%s err=%s", code, out, stderr)
		}

		// 4. check-symbols fails BEFORE audit.
		out, stderr, code = runCLI(t, project, state, env, "check-symbols")
		if code == 0 || !strings.Contains(out+stderr, "VMAKE_E_VISIBILITY") {
			t.Fatalf("check-symbols should fail with VMAKE_E_VISIBILITY: exit=%d out=%s err=%s", code, out, stderr)
		}

		// 5. config check and config check --all fail with VMAKE_E_VISIBILITY.
		for _, args := range [][]string{{"config", "check"}, {"config", "check", "--all"}} {
			out, stderr, code = runCLI(t, project, state, env, args...)
			if code == 0 || !strings.Contains(out+stderr, "VMAKE_E_VISIBILITY") {
				t.Fatalf("%v should fail with VMAKE_E_VISIBILITY: exit=%d out=%s err=%s", args, code, out, stderr)
			}
		}

		// 6. deps check --json reports structured visibility issue and exits non-zero.
		out, stderr, code = runCLI(t, project, state, env, "deps", "check", "--json")
		if code == 0 {
			t.Fatalf("deps check --json should exit non-zero: out=%s err=%s", out, stderr)
		}
		var checkEnv depsCheckEnvelope
		if err := json.Unmarshal([]byte(out), &checkEnv); err != nil {
			t.Fatalf("decode deps check json: %v\n%s", err, out)
		}
		if checkEnv.Status != "error" || len(checkEnv.Issues) != 1 {
			t.Fatalf("unexpected deps check envelope: %+v", checkEnv)
		}
		iss := checkEnv.Issues[0]
		if iss.Code != pipeline.CodeVisibility || iss.Kind != "visibility" || iss.Unit != "default" ||
			iss.From != "//app" || iss.To != "//hal" || iss.Rule != "app-layer" || iss.Message == "" {
			t.Fatalf("deps check issue missing structured fields: %+v", iss)
		}

		// 7. inspect preserves COMPLETE data + error diagnostic and exits 0.
		out, stderr, code = runCLI(t, project, state, env, "inspect")
		if code != 0 {
			t.Fatalf("inspect should exit 0 on visibility violation: exit=%d err=%s out=%s", code, stderr, out)
		}
		doc := decodeInspectEnvelope(t, out)
		if doc.Status != "ok" || doc.Data == nil || len(doc.Data.Packages) != 3 {
			t.Fatalf("inspect lost data on visibility violation: %+v", doc)
		}
		if len(doc.Diagnostics) != 1 {
			t.Fatalf("expected 1 visibility diagnostic, got %+v", doc.Diagnostics)
		}
		d := doc.Diagnostics[0]
		if d.Severity != "error" || d.Code != pipeline.CodeVisibility || d.Unit != "default" ||
			d.From != "//app" || d.To != "//hal" || d.Rule != "app-layer" {
			t.Fatalf("unexpected inspect visibility diagnostic: %+v", d)
		}

		// 8. inspect --batch preserves COMPLETE data + error diagnostic and exits 0.
		batchOut, batchErr, batchCode := runCLIWithStdin(t, project, state, env, `{"id":"v1"}`+"\n"+`{"id":"v2","noTargets":true}`+"\n", "inspect", "--batch", "-")
		if batchCode != 0 {
			t.Fatalf("batch inspect should exit 0 on visibility violation: exit=%d err=%s out=%s", batchCode, batchErr, batchOut)
		}
		docs := decodeInspectBatchLines(t, batchOut)
		if len(docs) != 2 || docs[0].Status != "ok" || docs[0].Data == nil || len(docs[0].Diagnostics) != 1 || docs[0].Diagnostics[0].Code != pipeline.CodeVisibility {
			t.Fatalf("unexpected batch docs: %+v", docs)
		}
		if docs[1].Status != "ok" || docs[1].Data == nil || len(docs[1].Diagnostics) != 1 || docs[1].Diagnostics[0].Code != pipeline.CodeVisibility {
			t.Fatalf("unexpected batch noTargets doc: %+v", docs[1])
		}

		// 9. query and query targets print full output + error diagnostic on stderr and exit 0.
		qOut, qErr, qCode := runCLI(t, project, state, env, "query")
		if qCode != 0 || !strings.Contains(qOut, "//app") || !strings.Contains(qErr, pipeline.CodeVisibility) {
			t.Fatalf("query unexpected: code=%d out=%q err=%q", qCode, qOut, qErr)
		}
		qtOut, qtErr, qtCode := runCLI(t, project, state, env, "query", "targets")
		if qtCode != 0 || !strings.Contains(qtOut, "//app:app") || !strings.Contains(qtErr, pipeline.CodeVisibility) {
			t.Fatalf("query targets unexpected: code=%d out=%q err=%q", qtCode, qtOut, qtErr)
		}
	})
	_ = root
}

func TestVisibilityEdgeMatrix(t *testing.T) {
	state := canonicalTempDir(t)
	env := []string{"VMAKE_CACHE=" + canonicalTempDir(t), "VMAKE_TRUST_ALL=0"}

	// Verify target-level edges (AddDeps, AddPrivateDeps, AddObjectInputs, UseRequires, UseTargetOutput, SetTest)
	// AND inspect --no-targets only checks package-level edges.
	for _, tc := range []struct {
		name           string
		extraRequire   string
		targetBody     string
		wantNoTargets  int
		wantWithTarget int
	}{
		{
			name:          "AddDeps_target_only_normalized",
			targetBody:    `c.Target("app").SetKind(api.TargetVoid).AddDeps("//hal:hal").SetBuildFunc(func(*api.Package) error { return nil })`,
			wantNoTargets: 0, wantWithTarget: 1,
		},
		{
			name:          "AddPrivateDeps_normalized",
			targetBody:    `c.Target("app").SetKind(api.TargetVoid).AddPrivateDeps("//hal:hal").SetBuildFunc(func(*api.Package) error { return nil })`,
			wantNoTargets: 0, wantWithTarget: 1,
		},
		{
			name:          "AddObjectInputs_normalized",
			targetBody:    `c.Target("app").SetKind(api.TargetStatic).AddFiles("a.c").AddObjectInputs("//hal:obj")`,
			wantNoTargets: 0, wantWithTarget: 1,
		},
		{
			name:          "UseRequires_normalized",
			extraRequire:  `p.AddRequires("//hal")`,
			targetBody:    `c.Target("app").SetKind(api.TargetVoid).UseRequires().SetBuildFunc(func(*api.Package) error { return nil })`,
			wantNoTargets: 1, wantWithTarget: 1,
		},
		{
			name:          "UseTargetOutput_intra_unit_normalized",
			extraRequire:  `p.AddRequires("//hal")`,
			targetBody:    `t := c.Target("app").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error { return nil }); _ = t.UseTargetOutput("//hal:gen")`,
			wantNoTargets: 1, wantWithTarget: 1,
		},
		{
			name:          "SetTest_cross_package_checked",
			targetBody:    `c.Target("app_test").SetKind(api.TargetBinary).SetTest(true).AddFiles("a.c").AddDeps("//hal:hal")`,
			wantNoTargets: 0, wantWithTarget: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project := filepath.Join(canonicalTempDir(t), "project")
			writeProjectFile(t, filepath.Join(project, "vmake.json"), `{
  "roots": ["//app"],
  "visibility": {
    "default": "deny",
    "rules": [
      {"name": "app-no-hal", "from": ["//app"], "allow": ["//core"]},
      {"name": "core-ok", "from": ["//core"], "allow": ["//hal"]}
    ]
  }
}`)
			writeProjectFile(t, filepath.Join(project, "app", "a.c"), "int main(void){return 0;}\n")
			writeProjectFile(t, filepath.Join(project, "app", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//core")
	`+tc.extraRequire+`
	p.OnBuild(func(c *api.BuildContext) {
		`+tc.targetBody+`
	})
}`)
			writeProjectFile(t, filepath.Join(project, "core", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//hal")
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("core").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error { return nil })
	})
}`)
			writeProjectFile(t, filepath.Join(project, "hal", "h.c"), "int hal(void){return 1;}\n")
			writeProjectFile(t, filepath.Join(project, "hal", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("hal").SetKind(api.TargetStatic).AddFiles("h.c")
		c.Target("obj").SetKind(api.TargetObject).AddFiles("h.c")
		c.Target("gen").SetKind(api.TargetVoid).AddOutputs("out.txt").SetBuildFunc(func(*api.Package) error { return nil })
	})
}`)
			outNT, _, codeNT := runCLI(t, project, state, env, "inspect", "--no-targets")
			if codeNT != 0 {
				t.Fatalf("inspect --no-targets exit=%d out=%s", codeNT, outNT)
			}
			docNT := decodeInspectEnvelope(t, outNT)
			if got := countVisDiags(docNT.Diagnostics); got != tc.wantNoTargets {
				t.Fatalf("no-targets vis diags = %d, want %d (%+v)", got, tc.wantNoTargets, docNT.Diagnostics)
			}

			outFull, _, codeFull := runCLI(t, project, state, env, "inspect")
			if codeFull != 0 {
				t.Fatalf("inspect exit=%d out=%s", codeFull, outFull)
			}
			docFull := decodeInspectEnvelope(t, outFull)
			if got := countVisDiags(docFull.Diagnostics); got != tc.wantWithTarget {
				t.Fatalf("full inspect vis diags = %d, want %d (%+v)", got, tc.wantWithTarget, docFull.Diagnostics)
			}
		})
	}
}

func TestVisibilityFilterDepsInactiveBranchAndOnConfigureDeps(t *testing.T) {
	state := canonicalTempDir(t)
	env := []string{"VMAKE_CACHE=" + canonicalTempDir(t), "VMAKE_TRUST_ALL=0"}
	project := filepath.Join(canonicalTempDir(t), "project")
	writeProjectFile(t, filepath.Join(project, "vmake.json"), `{
  "roots": ["//app"],
  "visibility": {
    "default": "deny",
    "rules": [
      {"name": "app-rule", "from": ["//app"], "allow": ["//mid"]},
      {"name": "mid-rule", "from": ["//mid"], "allow": ["//safe"]}
    ]
  }
}`)
	writeProjectFile(t, filepath.Join(project, "app", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		c.Option("use_bad").SetType(api.OptionBool).SetDefault(false)
		c.Option("enable_mid_bad").SetType(api.OptionBool).SetDefault(false)
	})
	p.AddRequires("//mid")
	p.AddRequiresIf(api.Enabled("use_bad"), "//bad")
	p.OnConfigureDeps(func(c *api.DepConfigContext) {
		if c.Bool("enable_mid_bad") {
			c.SetDefault("//mid", "want_bad", true)
		}
	})
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("app").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error { return nil })
	})
}`)
	writeProjectFile(t, filepath.Join(project, "mid", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		c.Option("want_bad").SetType(api.OptionBool).SetDefault(false)
	})
	p.AddRequires("//safe")
	p.AddRequiresIf(api.Enabled("want_bad"), "//bad")
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("mid").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error { return nil })
	})
}`)
	writeProjectFile(t, filepath.Join(project, "safe", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("safe").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error { return nil })
	})
}`)
	writeProjectFile(t, filepath.Join(project, "bad", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("bad").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error { return nil })
	})
}`)

	// Default: both conditional branches inactive -> ZERO visibility violations!
	out, stderr, code := runCLI(t, project, state, env, "deps", "check", "--json")
	if code != 0 {
		t.Fatalf("inactive branches triggered false positive: exit=%d out=%s err=%s", code, out, stderr)
	}
	// Enable //app -> //bad directly -> violation!
	out, _, code = runCLI(t, project, state, env, "deps", "check", "--json", "-s", "//app:use_bad=true")
	if code == 0 || !strings.Contains(out, `"from": "//app"`) || !strings.Contains(out, `"to": "//bad"`) {
		t.Fatalf("active AddRequiresIf did not trigger violation: exit=%d out=%s", code, out)
	}
	// Enable //mid -> //bad via OnConfigureDeps -> violation!
	out, _, code = runCLI(t, project, state, env, "deps", "check", "--json", "-s", "//app:enable_mid_bad=true")
	if code == 0 || !strings.Contains(out, `"from": "//mid"`) || !strings.Contains(out, `"to": "//bad"`) {
		t.Fatalf("OnConfigureDeps-activated branch did not trigger violation: exit=%d out=%s", code, out)
	}
}

func TestVisibilityMultiUnitCrossUnitTargetOutputAndDeterministicSort(t *testing.T) {
	state := canonicalTempDir(t)
	env := []string{"VMAKE_CACHE=" + canonicalTempDir(t), "VMAKE_TRUST_ALL=0"}
	project := filepath.Join(canonicalTempDir(t), "project")
	writeProjectFile(t, filepath.Join(project, "vmake.json"), `{
  "visibility": {
    "default": "deny",
    "rules": [
      {"name": "rule-z", "from": ["//pack", "//b"], "allow": ["//allowed"]},
      {"name": "rule-a", "from": ["//pack"], "deny": ["//secret"]}
    ]
  }
}`)
	writeProjectFile(t, filepath.Join(project, "configs", "default.json"), `{
  "version": "1",
  "units": {
    "z_unit": {"root": "//pack"},
    "a_unit": {"root": "//b"},
    "boot": {"root": "//secret"}
  }
}`)
	writeProjectFile(t, filepath.Join(project, "secret", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("img").SetKind(api.TargetVoid).AddOutputs("boot.bin").SetBuildFunc(func(*api.Package) error { return nil })
	})
}`)
	writeProjectFile(t, filepath.Join(project, "shared", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("s").SetKind(api.TargetVoid).AddOutputs("s.bin").SetBuildFunc(func(*api.Package) error { return nil })
	})
}`)
	writeProjectFile(t, filepath.Join(project, "b", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//secret")
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("b").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error { return nil })
	})
}`)
	// z_unit's //pack consumes @boot://secret:img via cross-unit UseTargetOutput (violates BOTH rule-a and rule-z!).
	writeProjectFile(t, filepath.Join(project, "pack", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		t := c.Target("pack").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error { return nil })
		_ = t.UseTargetOutput("@boot://secret:img")
	})
}`)

	// Check deps check --json ordering: (unit, from, to, rule).
	out, _, code := runCLI(t, project, state, env, "deps", "check", "--json")
	if code == 0 {
		t.Fatalf("expected multi-unit visibility failure, got ok: %s", out)
	}
	var envDoc depsCheckEnvelope
	if err := json.Unmarshal([]byte(out), &envDoc); err != nil {
		t.Fatalf("decode json: %v\n%s", err, out)
	}
	var vis []pipeline.GraphIssue
	for _, iss := range envDoc.Issues {
		if iss.Kind == "visibility" {
			vis = append(vis, iss)
		}
	}
	if len(vis) != 3 {
		t.Fatalf("expected 3 sorted visibility issues, got %+v", vis)
	}
	wantOrder := [][4]string{
		{"a_unit", "//b", "//secret", "rule-z"},
		{"z_unit", "//pack", "//secret", "rule-a"},
		{"z_unit", "//pack", "//secret", "rule-z"},
	}
	for i, w := range wantOrder {
		got := [4]string{vis[i].Unit, vis[i].From, vis[i].To, vis[i].Rule}
		if got != w {
			t.Fatalf("vis[%d] = %v, want %v", i, got, w)
		}
	}

	// Verify inspect multi-unit diagnostics have the exact same sorted order and exit 0.
	iOut, _, iCode := runCLI(t, project, state, env, "inspect")
	if iCode != 0 {
		t.Fatalf("multi-unit inspect should exit 0, got %d: %s", iCode, iOut)
	}
	iDoc := decodeInspectEnvelope(t, iOut)
	if iDoc.Status != "ok" || iDoc.Data == nil || len(iDoc.Data.Units) != 3 {
		t.Fatalf("multi-unit inspect lost units: %+v", iDoc)
	}
	if len(iDoc.Diagnostics) != 3 {
		t.Fatalf("expected 3 inspect diagnostics, got %+v", iDoc.Diagnostics)
	}
	for i, w := range wantOrder {
		got := [4]string{iDoc.Diagnostics[i].Unit, iDoc.Diagnostics[i].From, iDoc.Diagnostics[i].To, iDoc.Diagnostics[i].Rule}
		if got != w {
			t.Fatalf("inspect diag[%d] = %v, want %v", i, got, w)
		}
	}

	// Verify multi-unit config check fails with VMAKE_E_VISIBILITY.
	cOut, cErr, cCode := runCLI(t, project, state, env, "config", "check")
	if cCode == 0 || !strings.Contains(cOut+cErr, pipeline.CodeVisibility) {
		t.Fatalf("multi-unit config check should fail with VMAKE_E_VISIBILITY: code=%d out=%s err=%s", cCode, cOut, cErr)
	}

	// Cross-unit SAME-package dependency must be exempt even under default:deny!
	sameProj := filepath.Join(canonicalTempDir(t), "samepkg")
	writeProjectFile(t, filepath.Join(sameProj, "vmake.json"), `{
  "visibility": {"default": "deny", "rules": []}
}`)
	writeProjectFile(t, filepath.Join(sameProj, "configs", "default.json"), `{
  "version": "1",
  "units": {
    "u1": {"root": "//shared", "entries": {"//shared": {"options": {"role": "producer"}}}},
    "u2": {"root": "//shared", "entries": {"//shared": {"options": {"role": "consumer"}}}}
  }
}`)
	writeProjectFile(t, filepath.Join(sameProj, "shared", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		c.Option("role").SetType(api.OptionChoice).SetValues("producer", "consumer").SetDefault("producer")
	})
	p.OnBuild(func(c *api.BuildContext) {
		if c.String("role") == "producer" {
			c.Target("prod").SetKind(api.TargetVoid).AddOutputs("p.bin").SetBuildFunc(func(*api.Package) error { return nil })
		} else {
			t := c.Target("cons").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error { return nil })
			_ = t.UseTargetOutput("@u1://shared:prod")
		}
	})
}`)
	sOut, sErr, sCode := runCLI(t, sameProj, state, env, "deps", "check", "--json")
	if sCode != 0 {
		t.Fatalf("cross-unit same-package should be exempt: exit=%d out=%s err=%s", sCode, sOut, sErr)
	}
}

func TestVisibilityRemoteContainerIgnoredAndRemoteSourceExemption(t *testing.T) {
	state := canonicalTempDir(t)
	env := []string{"VMAKE_CACHE=" + canonicalTempDir(t), "VMAKE_TRUST_ALL=0"}
	project := filepath.Join(canonicalTempDir(t), "project")

	// Remote/path container has its own strict visibility: default:deny which MUST be parsed and ignored!
	writeProjectFile(t, filepath.Join(project, "sdk", "vmake.json"), `{
  "visibility": {"default": "deny", "rules": [{"name": "sdk-block", "from": ["..."], "allow": []}]}
}`)
	writeProjectFile(t, filepath.Join(project, "sdk", "a", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//b")
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("a").SetKind(api.TargetVoid).AddDeps("//b:b").SetBuildFunc(func(*api.Package) error { return nil })
	})
}`)
	writeProjectFile(t, filepath.Join(project, "sdk", "b", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("b").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error { return nil })
	})
}`)

	// Root vmake.json has default:deny, allows //app -> vendor/sdk/..., and does NOT mention vendor/sdk/a in any rule.
	// vendor/sdk/a -> vendor/sdk/b must be default-exempt as a remote source!
	writeProjectFile(t, filepath.Join(project, "vmake.json"), `{
  "roots": ["//app"],
  "modules": {"vendor/sdk": {"path": "sdk"}},
  "visibility": {
    "default": "deny",
    "rules": [
      {"name": "app-ok", "from": ["//app"], "allow": ["vendor/sdk/..."]}
    ]
  }
}`)
	writeProjectFile(t, filepath.Join(project, "app", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("vendor/sdk/a")
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("app").SetKind(api.TargetVoid).AddDeps("vendor/sdk/a:a").SetBuildFunc(func(*api.Package) error { return nil })
	})
}`)

	out, stderr, code := runCLI(t, project, state, env, "deps", "check", "--json")
	if code != 0 {
		t.Fatalf("remote container visibility not ignored or remote source not default-exempt: exit=%d out=%s err=%s", code, out, stderr)
	}

	// Now add an explicit root rule matching remote source vendor/sdk/a -> must be enforced!
	writeProjectFile(t, filepath.Join(project, "vmake.json"), `{
  "roots": ["//app"],
  "modules": {"vendor/sdk": {"path": "sdk"}},
  "visibility": {
    "default": "deny",
    "rules": [
      {"name": "app-ok", "from": ["//app"], "allow": ["vendor/sdk/..."]},
      {"name": "sdk-no-b", "from": ["vendor/sdk/a"], "deny": ["vendor/sdk/b"]}
    ]
  }
}`)
	out, _, code = runCLI(t, project, state, env, "deps", "check", "--json")
	if code == 0 || !strings.Contains(out, `"rule": "sdk-no-b"`) {
		t.Fatalf("explicit root rule on remote source not enforced: exit=%d out=%s", code, out)
	}
}

func TestVisibilityConfigErrorFailClosedAcrossCommands(t *testing.T) {
	state := canonicalTempDir(t)
	env := []string{"VMAKE_CACHE=" + canonicalTempDir(t), "VMAKE_TRUST_ALL=0"}
	project := filepath.Join(canonicalTempDir(t), "project")
	writeProjectFile(t, filepath.Join(project, "vmake.json"), `{
  "roots": ["//"],
  "visibility": {"rules": []}
}`)
	writeProjectFile(t, filepath.Join(project, "configs", "default.json"), `{"version":"1"}`)
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("app").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error { return nil })
	})
}`)

	for _, args := range [][]string{
		{"build"},
		{"rebuild"},
		{"test"},
		{"check-symbols"},
		{"config", "check"},
		{"config", "check", "--all"},
		{"deps", "check"},
		{"deps", "check", "--json"},
		{"query"},
		{"inspect"},
		{"inspect", "--no-targets"},
	} {
		out, stderr, code := runCLI(t, project, state, env, args...)
		if code == 0 {
			t.Errorf("%v unexpectedly succeeded on invalid visibility config", args)
		}
		if !strings.Contains(out+stderr, pipeline.CodeVisibilityConfig) {
			t.Errorf("%v missing %s: out=%s err=%s", args, pipeline.CodeVisibilityConfig, out, stderr)
		}
	}

	bOut, _, bCode := runCLIWithStdin(t, project, state, env, `{"id":"c1"}`+"\n", "inspect", "--batch", "-")
	if bCode != 1 {
		t.Fatalf("batch inspect on invalid visibility config exit = %d, want 1", bCode)
	}
	docs := decodeInspectBatchLines(t, bOut)
	if len(docs) != 1 || docs[0].Status != "error" || len(docs[0].Diagnostics) != 1 || docs[0].Diagnostics[0].Code != pipeline.CodeVisibilityConfig {
		t.Fatalf("batch inspect diagnostic unexpected: %+v", docs)
	}
}

func TestVisibilityCombinedIssuesAndRootPackageEndToEnd(t *testing.T) {
	state := canonicalTempDir(t)
	env := []string{"VMAKE_CACHE=" + canonicalTempDir(t), "VMAKE_TRUST_ALL=0"}
	project := filepath.Join(canonicalTempDir(t), "project")
	writeProjectFile(t, filepath.Join(project, "vmake.json"), `{
  "roots": ["//"],
  "visibility": {
    "default": "deny",
    "rules": [
      {"name": "root-only-core", "from": ["//..."], "allow": ["//core"]}
    ]
  }
}`)
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//core", "//hal")
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("root_app").SetKind(api.TargetVoid).AddDeps("//core:core", "//core:missing_target").SetBuildFunc(func(*api.Package) error { return nil })
		c.Target("root_test").SetKind(api.TargetBinary).SetTest(true).AddFiles("t.c").AddDeps("//hal:hal")
	})
}`)
	writeProjectFile(t, filepath.Join(project, "t.c"), "int main(void){return 0;}\n")
	writeProjectFile(t, filepath.Join(project, "core", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("core").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error { return nil })
	})
}`)
	writeProjectFile(t, filepath.Join(project, "hal", "h.c"), "int hal(void){return 1;}\n")
	writeProjectFile(t, filepath.Join(project, "hal", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("hal").SetKind(api.TargetStatic).AddFiles("h.c")
	})
}`)

	// deps check --json must combine missing-dependency and visibility issues together!
	out, _, code := runCLI(t, project, state, env, "deps", "check", "--json")
	if code == 0 {
		t.Fatalf("deps check --json unexpectedly succeeded: %s", out)
	}
	var envDoc depsCheckEnvelope
	if err := json.Unmarshal([]byte(out), &envDoc); err != nil {
		t.Fatalf("decode json: %v\n%s", err, out)
	}
	var sawMissing, sawVis bool
	for _, iss := range envDoc.Issues {
		if iss.Kind == "missing-dependency" {
			sawMissing = true
		}
		if iss.Kind == "visibility" && iss.Code == pipeline.CodeVisibility && iss.From == "//" && iss.To == "//hal" && iss.Rule == "root-only-core" {
			sawVis = true
		}
	}
	if !sawMissing || !sawVis {
		t.Fatalf("expected both missing-dependency and visibility issues, got %+v", envDoc.Issues)
	}

	// Fix missing_target so only SetTest cross-package // -> //hal remains (without AddRequires //hal):
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//core")
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("root_app").SetKind(api.TargetVoid).AddDeps("//core:core").SetBuildFunc(func(*api.Package) error { return nil })
		c.Target("root_test").SetKind(api.TargetBinary).SetTest(true).AddFiles("t.c").AddDeps("//hal:hal")
	})
}`)
	writeProjectFile(t, filepath.Join(project, "core", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//hal")
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("core").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error { return nil })
	})
}`)
	writeProjectFile(t, filepath.Join(project, "vmake.json"), `{
  "roots": ["//"],
  "visibility": {
    "default": "deny",
    "rules": [
      {"name": "root-only-core", "from": ["//..."], "allow": ["//core"]},
      {"name": "core-to-hal", "from": ["//core"], "allow": ["//hal"]}
    ]
  }
}`)
	tOut, tErr, tCode := runCLI(t, project, state, env, "test")
	if tCode == 0 || !strings.Contains(tOut+tErr, pipeline.CodeVisibility) {
		t.Fatalf("vmake test should fail on SetTest cross-package visibility violation: code=%d out=%s err=%s", tCode, tOut, tErr)
	}
}

func countVisDiags(diags []inspectDiagnostic) int {
	n := 0
	for _, d := range diags {
		if d.Code == pipeline.CodeVisibility {
			n++
		}
	}
	return n
}
