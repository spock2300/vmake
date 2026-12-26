package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spock2300/vmake/internal/gitboundary"
)

func runCLIWithStdin(t *testing.T, workDir, state string, env []string, stdin string, args ...string) (string, string, int) {
	t.Helper()
	vars := cliTestEnv(t, workDir, state, env, args)
	set := func(key, value string, unset bool) func() {
		old, exists := os.LookupEnv(key)
		t.Setenv(key, value)
		if unset {
			if err := os.Unsetenv(key); err != nil {
				t.Fatal(err)
			}
		}
		return func() {
			if exists {
				os.Setenv(key, old)
			} else {
				os.Unsetenv(key)
			}
		}
	}
	for key, value := range vars {
		defer set(key, value, false)()
	}
	for _, key := range gitboundary.LocatorEnv() {
		defer set(key, "", true)()
	}
	if workDir == "" {
		workDir = vars["TMPDIR"]
	}
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(workDir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(previous)
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr, runEnv{Stdin: strings.NewReader(stdin)})
	return stdout.String(), stderr.String(), code
}

func decodeInspectBatchLines(t *testing.T, stdout string) []*inspectEnvelope {
	t.Helper()
	if stdout == "" {
		return nil
	}
	if !strings.HasSuffix(stdout, "\n") {
		t.Fatalf("batch stdout missing trailing newline:\n%q", stdout)
	}
	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	out := make([]*inspectEnvelope, 0, len(lines))
	for i, line := range lines {
		var env inspectEnvelope
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("line %d is not valid JSON: %v\nline=%q", i+1, err, line)
		}
		if !env.Batch {
			t.Fatalf("line %d missing batch:true: %+v", i+1, env)
		}
		if env.ID == "" {
			t.Fatalf("line %d missing id: %+v", i+1, env)
		}
		out = append(out, &env)
	}
	return out
}

func TestInspectBatchSingleEquivalenceAndOrdering(t *testing.T) {
	root := canonicalTempDir(t)
	project := writeInspectProject(t, root)
	writeExtensionFile(t, filepath.Join(project, "configs", "default.json"), `{"version":"1","entries":{"//":{"options":{"with_dep":true,"label":"def"}}}}`)
	writeExtensionFile(t, filepath.Join(project, "configs", "nodep.json"), `{"version":"1","entries":{"//":{"options":{"with_dep":false,"label":"nodep"}}}}`)
	writeExtensionFile(t, filepath.Join(project, "configs", "multi.json"), `{
  "version": "1",
  "units": {
    "u1": {"root": "//", "entries": {"//": {"options": {"with_dep": true, "label": "u1"}}}},
    "u2": {"root": "//dep", "entries": {"//dep": {"options": {"dep_mode": "slow"}}}}
  }
}`)

	requests := []string{
		`{"id":"r-default"}`,
		`{"id":"r-nodep","config":"nodep"}`,
		`{"id":"r-set","config":"default","set":["//:retries=9","//dep:dep_mode=slow"]}`,
		`{"id":"r-notargets","config":"default","noTargets":true}`,
		`{"id":"r-multi-all","config":"multi"}`,
		`{"id":"r-multi-u2","config":"multi","units":["u2"],"set":["@u2://dep:dep_mode=fast"]}`,
		`{"id":"r-bad-opt","config":"default","set":["//:unknown_opt=1"]}`,
		`{"id":"r-bad-unit","config":"default","units":["u1"]}`,
		`{"id":"r-missing-cfg","config":"does_not_exist"}`,
	}

	batchFile := filepath.Join(root, "requests.jsonl")
	writeExtensionFile(t, batchFile, strings.Join(requests, "\n")+"\n")

	state := canonicalTempDir(t)
	cache := canonicalTempDir(t)
	env := []string{"VMAKE_CACHE=" + cache, "VMAKE_TRUST_ALL=0"}

	batchOut, batchErr, batchCode := runCLI(t, project, state, env, "inspect", "--batch", batchFile)
	if batchCode != 1 {
		t.Fatalf("batch exit = %d, want 1 (stderr=%q)", batchCode, batchErr)
	}
	got := decodeInspectBatchLines(t, batchOut)
	if len(got) != len(requests) {
		t.Fatalf("got %d lines, want %d", len(got), len(requests))
	}

	wantSingleArgs := []struct {
		id         string
		wantStatus string
		args       []string
	}{
		{"r-default", "ok", []string{"inspect"}},
		{"r-nodep", "ok", []string{"inspect", "-c", "nodep"}},
		{"r-set", "ok", []string{"inspect", "-c", "default", "-s", "//:retries=9", "-s", "//dep:dep_mode=slow"}},
		{"r-notargets", "ok", []string{"inspect", "-c", "default", "--no-targets"}},
		{"r-multi-all", "ok", []string{"inspect", "-c", "multi"}},
		{"r-multi-u2", "ok", []string{"inspect", "-c", "multi", "--unit", "u2", "-s", "@u2://dep:dep_mode=fast"}},
		{"r-bad-opt", "error", []string{"inspect", "-c", "default", "-s", "//:unknown_opt=1"}},
		{"r-bad-unit", "error", []string{"inspect", "-c", "default", "--unit", "u1"}},
		{"r-missing-cfg", "error", []string{"inspect", "-c", "does_not_exist"}},
	}

	for i, tc := range wantSingleArgs {
		if got[i].ID != tc.id {
			t.Fatalf("line %d id = %q, want %q", i, got[i].ID, tc.id)
		}
		if got[i].Status != tc.wantStatus {
			t.Fatalf("%s status = %q, want %q (diags=%+v)", tc.id, got[i].Status, tc.wantStatus, got[i].Diagnostics)
		}
		singleOut, _, _ := runCLI(t, project, state, env, tc.args...)
		single := decodeInspectEnvelope(t, singleOut)
		if single.Batch || single.ID != "" {
			t.Fatalf("single inspect unexpectedly set batch=%v id=%q", single.Batch, single.ID)
		}
		if got[i].SchemaVersion != single.SchemaVersion || got[i].Command != single.Command || got[i].Status != single.Status {
			t.Fatalf("%s envelope header mismatch:\nbatch=%+v\nsingle=%+v", tc.id, got[i], single)
		}
		if !reflect.DeepEqual(got[i].Data, single.Data) {
			bGot, _ := json.Marshal(got[i].Data)
			bWant, _ := json.Marshal(single.Data)
			t.Fatalf("%s data mismatch:\nbatch:  %s\nsingle: %s", tc.id, bGot, bWant)
		}
		if !reflect.DeepEqual(got[i].Diagnostics, single.Diagnostics) {
			t.Fatalf("%s diagnostics mismatch:\nbatch:  %+v\nsingle: %+v", tc.id, got[i].Diagnostics, single.Diagnostics)
		}
	}

	// Verify stdin mode ("-") with all-ok requests exits 0.
	okInput := strings.Join(requests[:6], "\n") + "\n"
	stdinOut, stdinErr, stdinCode := runCLIWithStdin(t, project, state, env, okInput, "inspect", "--batch", "-")
	if stdinCode != 0 {
		t.Fatalf("stdin batch exit = %d, want 0 (stderr=%q)", stdinCode, stdinErr)
	}
	stdinDocs := decodeInspectBatchLines(t, stdinOut)
	if len(stdinDocs) != 6 {
		t.Fatalf("stdin batch returned %d docs, want 6", len(stdinDocs))
	}
	for i := range stdinDocs {
		if !reflect.DeepEqual(stdinDocs[i], got[i]) {
			t.Fatalf("stdin doc %d differs from file doc", i)
		}
	}
}

func TestInspectBatchProtocolAndMutualExclusionExit2(t *testing.T) {
	root := canonicalTempDir(t)
	project := writeInspectProject(t, root)
	state := canonicalTempDir(t)
	env := []string{"VMAKE_CACHE=" + canonicalTempDir(t), "VMAKE_TRUST_ALL=0"}

	// Mutually exclusive CLI flags.
	for _, args := range [][]string{
		{"inspect", "--batch", "-", "-c", "default"},
		{"inspect", "--batch", "-", "-s", "//:retries=1"},
		{"inspect", "--batch", "-", "--unit", "u1"},
		{"inspect", "--batch", "-", "--no-targets"},
		{"inspect", "--batch", ""},
		{"inspect", "--batch", filepath.Join(root, "missing.jsonl")},
	} {
		stdout, stderr, code := runCLIWithStdin(t, project, state, env, `{"id":"a"}`+"\n", args...)
		if code != 2 {
			t.Errorf("%v: exit = %d, want 2 (stdout=%q stderr=%q)", args, code, stdout, stderr)
		}
		if stdout != "" {
			t.Errorf("%v: expected empty stdout on exit 2, got %q", args, stdout)
		}
	}

	// Empty batch input -> exit 0, empty stdout.
	stdout, stderr, code := runCLIWithStdin(t, project, state, env, "", "inspect", "--batch", "-")
	if code != 0 || stdout != "" {
		t.Fatalf("empty batch: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// Bad JSON / schema / duplicate id cases -> exit 2.
	badInputs := []struct {
		name  string
		input string
		lines int
	}{
		{"invalid_json", "{not-json}\n", 0},
		{"null_object", "null\n", 0},
		{"array_object", "[]\n", 0},
		{"trailing_tokens", `{"id":"a"}{"id":"b"}` + "\n", 0},
		{"empty_line", "\n", 0},
		{"missing_id", `{"config":"default"}` + "\n", 0},
		{"empty_id", `{"id":""}` + "\n", 0},
		{"whitespace_id", `{"id":"   "}` + "\n", 0},
		{"non_string_id", `{"id":123}` + "\n", 0},
		{"unknown_field", `{"id":"a","select":["packages"]}` + "\n", 0},
		{"bad_config_type", `{"id":"a","config":42}` + "\n", 0},
		{"null_config", `{"id":"a","config":null}` + "\n", 0},
		{"bad_set_type", `{"id":"a","set":"//:x=1"}` + "\n", 0},
		{"bad_set_elem", `{"id":"a","set":[123]}` + "\n", 0},
		{"null_set", `{"id":"a","set":null}` + "\n", 0},
		{"bad_units_type", `{"id":"a","units":"u1"}` + "\n", 0},
		{"bad_units_elem", `{"id":"a","units":[null]}` + "\n", 0},
		{"bad_notargets_type", `{"id":"a","noTargets":"true"}` + "\n", 0},
		{"null_notargets", `{"id":"a","noTargets":null}` + "\n", 0},
		{"duplicate_id", `{"id":"dup"}` + "\n" + `{"id":"dup"}` + "\n", 1},
	}
	for _, tc := range badInputs {
		t.Run(tc.name, func(t *testing.T) {
			out, stderr, code := runCLIWithStdin(t, project, state, env, tc.input, "inspect", "--batch", "-")
			if code != 2 {
				t.Fatalf("exit = %d, want 2 (stdout=%q stderr=%q)", code, out, stderr)
			}
			docs := decodeInspectBatchLines(t, out)
			if len(docs) != tc.lines {
				t.Fatalf("got %d valid lines before exit 2, want %d", len(docs), tc.lines)
			}
		})
	}
}

type flushTrackingBuffer struct {
	bytes.Buffer
	flushes []int
}

func (b *flushTrackingBuffer) Flush() error {
	b.flushes = append(b.flushes, b.Len())
	return nil
}

func TestInspectBatchPerLineFlush(t *testing.T) {
	root := canonicalTempDir(t)
	project := writeInspectProject(t, root)
	state := canonicalTempDir(t)

	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(project); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(previous)
	t.Setenv("VMAKE_HOME", state)
	t.Setenv("VMAKE_CACHE", canonicalTempDir(t))
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(project))

	stdout := &flushTrackingBuffer{}
	var stderr bytes.Buffer
	input := strings.Join([]string{
		`{"id":"first"}`,
		`{"id":"second","noTargets":true}`,
		`{"id":"third","set":["//:retries=7"]}`,
	}, "\n") + "\n"

	code := run([]string{"inspect", "--batch", "-"}, stdout, &stderr, runEnv{Stdin: strings.NewReader(input)})
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %q", code, stderr.String())
	}
	if len(stdout.flushes) != 3 {
		t.Fatalf("flushes = %v, want 3 per-line flushes", stdout.flushes)
	}
	if !(stdout.flushes[0] > 0 && stdout.flushes[1] > stdout.flushes[0] && stdout.flushes[2] > stdout.flushes[1]) {
		t.Fatalf("expected strictly increasing flush offsets, got %v", stdout.flushes)
	}
}

func TestInspectBatchStdoutAndPanicIsolation(t *testing.T) {
	root := canonicalTempDir(t)
	project := filepath.Join(root, "project")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main
import (
	"fmt"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	fmt.Println("STDOUT_NOISE_MAIN")
	println("STDERR_NOISE_MAIN")
	p.OnConfig(func(c *api.ConfigContext) {
		fmt.Println("STDOUT_NOISE_CONFIG")
		c.Option("boom").SetType(api.OptionChoice).SetValues("none", "config", "build").SetDefault("none")
	})
	p.OnConfigureDeps(func(c *api.DepConfigContext) {
		if c.String("boom") == "config" {
			panic("config_panic_sentinel")
		}
	})
	p.OnBuild(func(c *api.BuildContext) {
		fmt.Println("STDOUT_NOISE_BUILD")
		if c.String("boom") == "build" {
			panic("build_panic_sentinel")
		}
		c.Target("app").SetKind(api.TargetVoid).SetBuildFunc(func(*api.ActionContext) error { return nil })
	})
}`)

	input := strings.Join([]string{
		`{"id":"ok1"}`,
		`{"id":"panic-cfg","set":["//:boom=config"]}`,
		`{"id":"panic-bld","set":["//:boom=build"]}`,
		`{"id":"ok2","set":["//:boom=none"]}`,
	}, "\n") + "\n"

	stdout, stderr, code := runCLIWithStdin(t, project, canonicalTempDir(t), []string{"VMAKE_CACHE=" + canonicalTempDir(t)}, input, "inspect", "--batch", "-")
	if code != 1 {
		t.Fatalf("exit = %d, want 1 (stderr=%q)", code, stderr)
	}
	if strings.Contains(stdout, "STDOUT_NOISE") || strings.Contains(stdout, "STDERR_NOISE") {
		t.Fatalf("script output leaked into batch JSONL stdout:\n%s", stdout)
	}
	docs := decodeInspectBatchLines(t, stdout)
	if len(docs) != 4 {
		t.Fatalf("got %d docs, want 4", len(docs))
	}
	if docs[0].Status != "ok" || docs[0].ID != "ok1" {
		t.Fatalf("doc 0 unexpected: %+v", docs[0])
	}
	if docs[1].Status != "error" || docs[1].ID != "panic-cfg" || len(docs[1].Diagnostics) == 0 || !strings.Contains(docs[1].Diagnostics[0].Message, "config_panic_sentinel") {
		t.Fatalf("doc 1 expected config panic error, got: %+v", docs[1])
	}
	// OnBuild panic is caught by target declaration as VMAKE_W_TARGET_DECLARE warning (same as single inspect) or error;
	// verify single inspect equivalence and framing integrity!
	singleOut, _, _ := runCLI(t, project, canonicalTempDir(t), []string{"VMAKE_CACHE=" + canonicalTempDir(t)}, "inspect", "-s", "//:boom=build")
	single := decodeInspectEnvelope(t, singleOut)
	if docs[2].Status != single.Status || !reflect.DeepEqual(docs[2].Diagnostics, single.Diagnostics) {
		t.Fatalf("doc 2 mismatch vs single inspect:\nbatch=%+v\nsingle=%+v", docs[2], single)
	}
	if docs[3].Status != "ok" || docs[3].ID != "ok2" || docs[3].Data == nil {
		t.Fatalf("doc 3 should still succeed after earlier panics: %+v", docs[3])
	}
}

func TestInspectBatchStrictReadOnlyAndOffline(t *testing.T) {
	t.Run("no_vmake_or_gitignore_created", func(t *testing.T) {
		root := canonicalTempDir(t)
		project := filepath.Join(root, "project")
		state := filepath.Join(root, "state")
		writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("app").SetKind(api.TargetVoid).SetBuildFunc(func(*api.ActionContext) error { return nil })
	})
}`)
		// Put a .git marker to ensure single inspect's initializeRoot would have created .vmake/.gitignore,
		// while batch mode MUST NOT create them.
		if err := os.MkdirAll(filepath.Join(project, ".git"), 0755); err != nil {
			t.Fatal(err)
		}
		before := inspectTree(t, root)
		input := `{"id":"full"}` + "\n" + `{"id":"notargets","noTargets":true}` + "\n"
		out, stderr, code := runCLIWithStdin(t, project, state, []string{"VMAKE_CACHE=" + filepath.Join(root, "cache"), "VMAKE_TRUST_ALL=0"}, input, "inspect", "--batch", "-")
		if code != 0 {
			t.Fatalf("exit = %d, stderr = %q", code, stderr)
		}
		docs := decodeInspectBatchLines(t, out)
		if len(docs) != 2 || docs[0].Status != "ok" || docs[1].Status != "ok" {
			t.Fatalf("unexpected docs: %+v", docs)
		}
		if after := inspectTree(t, root); !maps.Equal(before, after) {
			t.Fatalf("batch inspect mutated project or state:\nbefore=%v\nafter=%v", before, after)
		}
	})

	t.Run("existing_vmake_and_gitignore_untouched", func(t *testing.T) {
		root := canonicalTempDir(t)
		project := filepath.Join(root, "project")
		state := filepath.Join(root, "state")
		writeProjectFile(t, filepath.Join(project, ".gitignore"), "existing-ignore\n")
		writeProjectFile(t, filepath.Join(project, ".vmake", "local.json"), `{"version":"1"}`)
		writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("app").SetKind(api.TargetVoid).SetBuildFunc(func(*api.ActionContext) error { return nil })
	})
}`)
		before := inspectTree(t, root)
		out, stderr, code := runCLIWithStdin(t, project, state, []string{"VMAKE_CACHE=" + filepath.Join(root, "cache"), "VMAKE_TRUST_ALL=0"}, `{"id":"check"}`+"\n", "inspect", "--batch", "-")
		if code != 0 {
			t.Fatalf("exit = %d, stderr = %q", code, stderr)
		}
		docs := decodeInspectBatchLines(t, out)
		if len(docs) != 1 || docs[0].Status != "ok" {
			t.Fatalf("unexpected docs: %+v", docs)
		}
		if after := inspectTree(t, root); !maps.Equal(before, after) {
			t.Fatalf("batch inspect modified existing .vmake/.gitignore:\nbefore=%v\nafter=%v", before, after)
		}
	})

	t.Run("missing_native_remote_not_materialized_no_network", func(t *testing.T) {
		root := canonicalTempDir(t)
		project := filepath.Join(root, "project")
		state := filepath.Join(root, "state")
		writeProjectFile(t, filepath.Join(project, "vmake.json"), `{"modules":{"vendor/sdk":"*"}}`)
		writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) { p.AddRequires("vendor/sdk") }`)
		writeProjectFile(t, filepath.Join(state, "repos", "vendor", "repo.json"), `{"type":"native","url":"https://example.invalid/{name}.git"}`)

		before := inspectTree(t, root)
		input := `{"id":"full"}` + "\n" + `{"id":"notargets","noTargets":true}` + "\n"
		out, _, code := runCLIWithStdin(t, project, state, []string{"VMAKE_CACHE=" + filepath.Join(root, "cache"), "VMAKE_TRUST_ALL=0"}, input, "inspect", "--batch", "-")
		if code != 1 {
			t.Fatalf("exit = %d, want 1", code)
		}
		docs := decodeInspectBatchLines(t, out)
		for i, doc := range docs {
			if doc.Status != "error" || len(doc.Diagnostics) != 1 || doc.Diagnostics[0].Code != "VMAKE_E_SOURCE_REQUIRED" {
				t.Fatalf("doc %d expected VMAKE_E_SOURCE_REQUIRED, got %+v", i, doc)
			}
		}
		if after := inspectTree(t, root); !maps.Equal(before, after) {
			t.Fatalf("missing remote source mutated workspace:\nbefore=%v\nafter=%v", before, after)
		}
	})

	t.Run("linked_native_module_works_readonly", func(t *testing.T) {
		root := canonicalTempDir(t)
		project := filepath.Join(root, "project")
		state := filepath.Join(root, "state")
		linked := filepath.Join(root, "linked-sdk")
		createDepsTestGitRepo(t, linked, map[string]string{
			"vmake.json": `{}`,
			"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("sdk").SetKind(api.TargetVoid).SetBuildFunc(func(*api.ActionContext) error { return nil })
	})
}`,
		}, "v1.0.0")
		writeProjectFile(t, filepath.Join(project, "vmake.json"), `{"repos":{"vendor":{"native":"https://example.invalid/{name}.git"}},"modules":{"vendor/sdk":"*"}}`)
		writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("vendor/sdk")
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("app").SetKind(api.TargetVoid).AddDeps("vendor/sdk:sdk").SetBuildFunc(func(*api.ActionContext) error { return nil })
	})
}`)
		writeProjectFile(t, filepath.Join(project, ".vmake", "local.json"), fmt.Sprintf(`{"version":"1","links":{"vendor/sdk":%q}}`, linked))

		before := inspectTree(t, root)
		out, stderr, code := runCLIWithStdin(t, project, state, []string{"VMAKE_CACHE=" + filepath.Join(root, "cache"), "VMAKE_TRUST_ALL=0"}, `{"id":"linked"}`+"\n", "inspect", "--batch", "-")
		if code != 0 {
			t.Fatalf("exit = %d, stderr = %q, stdout = %q", code, stderr, out)
		}
		docs := decodeInspectBatchLines(t, out)
		if len(docs) != 1 || docs[0].Status != "ok" {
			t.Fatalf("unexpected docs: %+v", docs)
		}
		pkg := inspectPackageNamed(t, docs[0].Data, "vendor/sdk")
		if !pkg.Linked || !pkg.SourcePresent || len(pkg.Targets) != 1 {
			t.Fatalf("linked sdk not properly inspected: %+v", pkg)
		}
		if after := inspectTree(t, root); !maps.Equal(before, after) {
			t.Fatalf("linked batch inspect mutated workspace:\nbefore=%v\nafter=%v", before, after)
		}
	})
}

func TestInspectBatchYaegiStateIsolationAndSingleSubprocessMetrics(t *testing.T) {
	root := canonicalTempDir(t)
	project := filepath.Join(root, "project")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main
import (
	"fmt"
	"github.com/spock2300/vmake/pkg/api"
)
var globalCounter = 0
var seenLabels []string

func Main(p *api.Package) {
	globalCounter++
	p.OnConfig(func(c *api.ConfigContext) {
		c.Option("label").SetType(api.OptionString).SetDefault("init")
	})
	p.OnBuild(func(c *api.BuildContext) {
		lbl := c.String("label")
		seenLabels = append(seenLabels, lbl)
		t := c.Target("app").SetKind(api.TargetVoid).SetBuildFunc(func(*api.ActionContext) error { return nil })
		t.SetMeta("counter", fmt.Sprintf("%d", globalCounter))
		t.SetMeta("seen_count", fmt.Sprintf("%d", len(seenLabels)))
		t.SetMeta("label", lbl)
	})
}`)

	const count = 8
	var lines []string
	for i := range count {
		lines = append(lines, fmt.Sprintf(`{"id":"req-%02d","set":["//:label=val-%02d"]}`, i, i))
	}
	batchFile := filepath.Join(root, "batch.jsonl")
	writeExtensionFile(t, batchFile, strings.Join(lines, "\n")+"\n")

	state := canonicalTempDir(t)
	cmd := newSubprocess(t, "TestExtensionBootstrapChild", project, []string{"VMAKE_TEST_EXT_DIR=" + state, "VMAKE_CACHE=" + canonicalTempDir(t)}, "inspect", "--batch", batchFile)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	start := time.Now()
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			t.Fatalf("subprocess exit %d: stderr=%q stdout=%q", exitErr.ExitCode(), stderr.String(), stdout.String())
		}
		t.Fatalf("subprocess run: %v", err)
	}
	elapsed := time.Since(start)
	var maxRSSKB int64
	if ru, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage); ok && ru != nil {
		maxRSSKB = ru.Maxrss
	}
	t.Logf("batch subprocess metrics: requests=%d elapsed=%s peak_rss_kb=%d", count, elapsed.Round(time.Millisecond), maxRSSKB)

	docs := decodeInspectBatchLines(t, stdout.String())
	if len(docs) != count {
		t.Fatalf("got %d docs, want %d", len(docs), count)
	}
	for i, doc := range docs {
		wantID := fmt.Sprintf("req-%02d", i)
		wantLabel := fmt.Sprintf("val-%02d", i)
		if doc.ID != wantID || doc.Status != "ok" {
			t.Fatalf("doc %d unexpected: id=%q status=%q diags=%+v", i, doc.ID, doc.Status, doc.Diagnostics)
		}
		pkg := inspectPackageNamed(t, doc.Data, "//")
		tgt := inspectTargetNamed(t, pkg, "app")
		if tgt.Meta["counter"] != "1" || tgt.Meta["seen_count"] != "1" || tgt.Meta["label"] != wantLabel {
			t.Fatalf("doc %d Yaegi state leaked across requests: meta=%+v", i, tgt.Meta)
		}
	}
}

func writeInspectPluginRepo(t *testing.T, state, pluginSource string) string {
	t.Helper()
	repo := filepath.Join(state, "extensions", "fixture")
	writeExtensionFile(t, filepath.Join(repo, "loader", "plugin.json"), `{"name":"test-extension-loader","entry":"main.go","enabled":true}`)
	writeExtensionFile(t, filepath.Join(repo, "loader", "main.go"), pluginSource)
	writeHealthyDefinition(t, filepath.Join(repo, "custom", "toolchain.json"), "custom")
	runGitLine(t, repo, "init", "-q", "-b", "master")
	runGitLine(t, repo, "remote", "add", "origin", "https://example.invalid/fixture.git")
	return repo
}

func writeInspectPluginProject(t *testing.T, project string) {
	t.Helper()
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//dep", "//tool")
	p.OnConfig(func(c *api.ConfigContext) {
		c.Option("mode").SetType(api.OptionString).SetDefault("fast")
	})
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("app").SetKind(api.TargetBinary).
			AddFiles("src/main.c").
			AddDeps("//dep:deplib").
			AddLdFlags("-Wl,-Map=" + c.BuildPath("app.map")).
			AddNamedOutput("manifest", c.BuildPath("manifest.json"))
		c.AddInstalls(c.BuildPath("licenses", "NOTICE.txt"), "share/NOTICE.txt")
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "src", "main.c"), "int main(void) { return 0; }\n")
	writeExtensionFile(t, filepath.Join(project, "dep", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("deplib").SetKind(api.TargetStatic).AddFiles("src/lib.c")
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "dep", "src", "lib.c"), "int dep(void) { return 1; }\n")
	writeExtensionFile(t, filepath.Join(project, "tool", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.SetCompilerIndependent(true) })
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("job").SetKind(api.TargetVoid).SetInstall(true).SetInstallDir("share").
			AddNamedOutput("out", c.BuildPath("job.txt"))
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "configs", "default.json"), `{"version":"1","global":{"toolchain":"custom"},"entries":{}}`)
}

func TestInspectBatchFullMatchesSingleWithExtensionPlugin(t *testing.T) {
	root := canonicalTempDir(t)
	project := filepath.Join(root, "project")
	state := filepath.Join(root, "state")
	writeInspectPluginRepo(t, state, `package main
import (
	"github.com/spf13/cobra"
	"github.com/spock2300/vmake/pkg/plugin"
)
func Main(ctx *plugin.Context) {
	ctx.AddSubCommand(&cobra.Command{Use: "noop", Short: "no-op", Run: func(cmd *cobra.Command, args []string) {}})
}
`)
	writeInspectPluginProject(t, project)
	writeExtensionFile(t, filepath.Join(root, "requests.jsonl"), `{"id":"full"}`+"\n"+`{"id":"notargets","noTargets":true}`+"\n")
	env := []string{"VMAKE_TRUST_ALL=0", "VMAKE_CACHE=" + filepath.Join(root, "cache")}
	if _, stderr, code := runCLI(t, project, state, env, "ext", "trust", "fixture"); code != 0 {
		t.Fatalf("trust fixture extension: %s", stderr)
	}

	singleOut, singleErr, singleCode := runSubprocess(t, project, state, env, "inspect")
	if singleCode != 0 {
		t.Fatalf("single inspect exit = %d, stderr = %q", singleCode, singleErr)
	}
	single := decodeInspectEnvelope(t, singleOut)
	if single.Status != "ok" || single.Data == nil {
		t.Fatalf("single inspect unexpected envelope: %+v", single)
	}
	app := inspectPackageNamed(t, single.Data, "//")
	if app.BuildDir == "" || app.BuildKey == "" {
		t.Fatalf("single inspect root layout missing: %+v", app)
	}
	appTarget := inspectTargetNamed(t, app, "app")
	if want := "-Wl,-Map=" + filepath.Join(app.BuildDir, "app.map"); !slices.Equal(appTarget.LdFlags, []string{want}) {
		t.Fatalf("single inspect ldFlags = %v, want [%s]", appTarget.LdFlags, want)
	}
	if want := filepath.Join(app.BuildDir, "manifest.json"); appTarget.NamedOutputs["manifest"] != want {
		t.Fatalf("single inspect named output = %q, want %q", appTarget.NamedOutputs["manifest"], want)
	}
	if len(appTarget.Installs) != 1 || appTarget.Installs[0].Source != filepath.Join(app.BuildDir, "licenses", "NOTICE.txt") {
		t.Fatalf("single inspect installs = %+v", appTarget.Installs)
	}
	toolPkg := inspectPackageNamed(t, single.Data, "//tool")
	if toolPkg.BuildDir == "" || toolPkg.BuildKey == "" {
		t.Fatalf("single inspect compiler-independent layout missing: %+v", toolPkg)
	}

	singleNoTargetsOut, singleNoTargetsErr, singleNoTargetsCode := runSubprocess(t, project, state, env, "inspect", "--no-targets")
	if singleNoTargetsCode != 0 {
		t.Fatalf("single inspect --no-targets exit = %d, stderr = %q", singleNoTargetsCode, singleNoTargetsErr)
	}
	singleNoTargets := decodeInspectEnvelope(t, singleNoTargetsOut)
	if pkg := inspectPackageNamed(t, singleNoTargets.Data, "//tool"); pkg.BuildDir != "" || pkg.BuildKey != "" {
		t.Fatalf("skipped plugin should still hide no-targets layout: %+v", pkg)
	}

	batchOut, batchErr, batchCode := runSubprocess(t, project, state, env, "inspect", "--batch", filepath.Join(root, "requests.jsonl"))
	if batchCode != 0 {
		t.Fatalf("batch inspect exit = %d, stderr = %q", batchCode, batchErr)
	}
	docs := decodeInspectBatchLines(t, batchOut)
	if len(docs) != 2 || docs[0].ID != "full" || docs[1].ID != "notargets" {
		t.Fatalf("batch inspect unexpected docs: %+v", docs)
	}
	if docs[0].Status != "ok" || !reflect.DeepEqual(docs[0].Data, single.Data) {
		bGot, _ := json.Marshal(docs[0].Data)
		bWant, _ := json.Marshal(single.Data)
		t.Fatalf("batch full data differs from single full:\nbatch:  %s\nsingle: %s", bGot, bWant)
	}
	if !reflect.DeepEqual(docs[0].Diagnostics, single.Diagnostics) {
		t.Fatalf("batch full diagnostics differ from single full:\nbatch:  %+v\nsingle: %+v", docs[0].Diagnostics, single.Diagnostics)
	}
	if docs[1].Status != "ok" || !reflect.DeepEqual(docs[1].Data, singleNoTargets.Data) {
		bGot, _ := json.Marshal(docs[1].Data)
		bWant, _ := json.Marshal(singleNoTargets.Data)
		t.Fatalf("batch no-targets data differs from single no-targets:\nbatch:  %s\nsingle: %s", bGot, bWant)
	}
	if !reflect.DeepEqual(docs[1].Diagnostics, singleNoTargets.Diagnostics) {
		t.Fatalf("batch no-targets diagnostics differ from single no-targets:\nbatch:  %+v\nsingle: %+v", docs[1].Diagnostics, singleNoTargets.Diagnostics)
	}
}

func TestInspectBatchDoesNotExecuteExtensionPlugin(t *testing.T) {
	root := canonicalTempDir(t)
	project := filepath.Join(root, "project")
	state := filepath.Join(root, "state")
	writeInspectPluginRepo(t, state, `package main
import (
	"os"
	"path/filepath"
	"github.com/spock2300/vmake/pkg/plugin"
)
func Main(ctx *plugin.Context) {
	_ = os.WriteFile(filepath.Join(ctx.RepoDir, "plugin-ran"), []byte("ran"), 0644)
	_ = os.WriteFile("plugin-cwd-ran", []byte("ran"), 0644)
}
`)
	writeInspectPluginProject(t, project)
	writeExtensionFile(t, filepath.Join(root, "requests.jsonl"), `{"id":"full"}`+"\n"+`{"id":"notargets","noTargets":true}`+"\n")
	env := []string{"VMAKE_TRUST_ALL=0", "VMAKE_CACHE=" + filepath.Join(root, "cache")}
	if _, stderr, code := runCLI(t, project, state, env, "ext", "trust", "fixture"); code != 0 {
		t.Fatalf("trust fixture extension: %s", stderr)
	}
	before := inspectTree(t, root)
	batchOut, batchErr, batchCode := runSubprocess(t, project, state, env, "inspect", "--batch", filepath.Join(root, "requests.jsonl"))
	if batchCode != 0 {
		t.Fatalf("batch inspect exit = %d, stderr = %q", batchCode, batchErr)
	}
	docs := decodeInspectBatchLines(t, batchOut)
	if len(docs) != 2 || docs[0].Status != "ok" || docs[1].Status != "ok" {
		t.Fatalf("batch inspect unexpected docs: %+v", docs)
	}
	if after := inspectTree(t, root); !maps.Equal(before, after) {
		t.Fatalf("batch inspect with extension plugin mutated workspace:\nbefore=%v\nafter=%v", before, after)
	}
	for _, marker := range []string{
		filepath.Join(state, "extensions", "fixture", "plugin-ran"),
		filepath.Join(project, "plugin-cwd-ran"),
	} {
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("batch inspect executed extension plugin and created %s: %v", marker, err)
		}
	}
}
