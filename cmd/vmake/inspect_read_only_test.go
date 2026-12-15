package main

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func inspectTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		out[path] = fmt.Sprint(info.Mode(), info.ModTime())
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			out[path] += fmt.Sprintf(" %x", sha256.Sum256(data))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func inspectWithoutChanges(t *testing.T, root, wantCode string, args ...string) *inspectEnvelope {
	t.Helper()
	project, state := filepath.Join(root, "project"), filepath.Join(root, "state")
	before := inspectTree(t, root)
	env := []string{"VMAKE_CACHE=" + filepath.Join(root, "cache"), "VMAKE_TRUST_ALL=0"}
	out, stderr, code := runCLI(t, project, state, env, append([]string{"inspect", "--no-targets"}, args...)...)
	if after := inspectTree(t, root); !maps.Equal(before, after) {
		t.Fatalf("inspection mutated project or state: before %v, after %v", before, after)
	}
	doc := decodeInspectEnvelope(t, out)
	if wantCode == "" {
		if code != 0 || doc.Data == nil || doc.Status != "ok" {
			t.Fatalf("exit %d: %s\n%s", code, stderr, out)
		}
	} else if code != 1 || doc.Status != "error" || doc.Data != nil || len(doc.Diagnostics) != 1 || doc.Diagnostics[0].Code != wantCode {
		t.Fatalf("expected %s, exit %d: %s\n%s", wantCode, code, stderr, out)
	}
	return doc
}

func TestInspectWithTargetsKeepsLayout(t *testing.T) {
	project := canonicalTempDir(t)
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}`)
	out, stderr, code := runInspectCommand(t, project, "inspect")
	if code != 0 {
		t.Fatal(stderr)
	}
	pkg := inspectPackageNamed(t, decodeInspectEnvelope(t, out).Data, "//")
	if pkg.BuildDir == "" || pkg.BuildKey == "" {
		t.Fatalf("ordinary inspection lost its layout: %+v", pkg)
	}
}

func TestInspectReadOnlyIndependentLayout(t *testing.T) {
	root := canonicalTempDir(t)
	writeProjectFile(t, filepath.Join(root, "project", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.SetCompilerIndependent(true) })
}`)
	pkg := inspectPackageNamed(t, inspectWithoutChanges(t, root, "").Data, "//")
	if pkg.BuildDir == "" || pkg.BuildKey == "" || pkg.SourceDir == "" {
		t.Fatalf("unexpected read-only layout: %+v", pkg)
	}
}

func TestInspectReadOnlyDeferredTypes(t *testing.T) {
	root := canonicalTempDir(t)
	writeProjectFile(t, filepath.Join(root, "project", "build.go"), `package main
import (
	"os/exec"
	"net/http"
	"github.com/spock2300/vmake/pkg/api"
)
func run(cmd *exec.Cmd, client *http.Client) error {
	if _, err := client.Get("invalid"); err != nil { return err }
	return cmd.Run()
}
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("job").SetKind(api.TargetVoid).SetBuildFunc(func(p *api.Package) error {
			return run(exec.Command("unused"), &http.Client{})
		})
	})
}`)
	inspectWithoutChanges(t, root, "")
}

func TestInspectReadOnlyMissingSources(t *testing.T) {
	root := canonicalTempDir(t)
	project := filepath.Join(root, "project")
	writeProjectFile(t, filepath.Join(project, "vmake.json"), `{"modules":{"vendor/sdk":{"path":"sdk"}}}`)
	writeProjectFile(t, filepath.Join(project, "sdk", "vmake.json"), `{}`)
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) { p.AddRequires("vendor/sdk/lib") }`)
	inspectWithoutChanges(t, root, "VMAKE_E_SOURCE_REQUIRED")
	writeProjectFile(t, filepath.Join(project, "sdk", "lib", "build.go"), "package main\nfunc Main( {\n")
	inspectWithoutChanges(t, root, "VMAKE_E_INSPECT")
	writeProjectFile(t, filepath.Join(project, ".vmake", "local.json"), `{"version":"1","links":{"vendor/sdk":"../missing"}}`)
	inspectWithoutChanges(t, root, "VMAKE_E_SOURCE_REQUIRED")
}

func TestInspectReadOnlyConfiguration(t *testing.T) {
	root := canonicalTempDir(t)
	project := filepath.Join(root, "project")
	writeProjectFile(t, filepath.Join(project, ".gitignore"), "keep")
	writeProjectFile(t, filepath.Join(project, "setting"), "board")
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		raw, err := os.ReadFile("setting")
		if err != nil { panic(err) }
		c.Option("model").SetDefault(string(raw))
	})
	p.OnBuild(func(c *api.BuildContext) { os.WriteFile("output", nil, 0644) })
}`)
	t.Setenv("PATH", t.TempDir()) // Configuration requires neither git nor a compiler.
	for _, value := range []string{"board", "override", "board"} {
		var args []string
		if value == "override" {
			args = []string{"--set", "//:model=override"}
		}
		doc := inspectWithoutChanges(t, root, "", args...)
		pkg := inspectPackageNamed(t, doc.Data, "//")
		if pkg.Options["model"] != value || pkg.Toolchain != "host" || pkg.BuildKey != "" || pkg.BuildDir != "" {
			t.Fatalf("unexpected configuration: %+v", pkg)
		}
	}
	inspectWithoutChanges(t, root, "VMAKE_E_OPTION", "--set", "unknown=value")
}

func TestInspectReadOnlyCallbacks(t *testing.T) {
	for _, test := range []struct{ name, imports, body string }{
		{"main", "os", `os.MkdirAll("side-effect", 0755)`},
		{"config", "os", `p.OnConfig(func(c *api.ConfigContext) { os.WriteFile("side-effect", []byte("changed"), 0644) })`},
		{"seed", "os", `p.OnConfig(func(c *api.ConfigContext) { c.KConfig("app").SetSeed(func() string { os.Remove("side-effect"); return "" }) })`},
		{"process", "os/exec", `exec.Command("unused")`},
		{"network", "net/http", `http.Get("invalid")`},
		{"command-method", "os/exec", `cmd := &exec.Cmd{}; cmd.Run()`},
		{"client-method", "net/http", `client := &http.Client{}; client.Get("invalid")`},
		{"default-client", "net/http", `http.DefaultClient.Get("invalid")`},
		{"copy", "fmt", `api.CopyFile("build.go", fmt.Sprint("side-effect"))`},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := canonicalTempDir(t)
			writeProjectFile(t, filepath.Join(root, "project", "side-effect"), "unchanged")
			writeProjectFile(t, filepath.Join(root, "project", "build.go"), fmt.Sprintf(`package main
import (
	%q
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) { %s }`, test.imports, test.body))
			doc := inspectWithoutChanges(t, root, "VMAKE_E_INSPECT")
			if !strings.Contains(doc.Diagnostics[0].Message, "read-only inspection") {
				t.Fatalf("missing rejection reason: %+v", doc.Diagnostics)
			}
		})
	}
}

func TestInspectReadOnlyNative(t *testing.T) {
	root := canonicalTempDir(t)
	project, state := filepath.Join(root, "project"), filepath.Join(root, "state")
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) { p.AddRequires("vendor/sdk") }`)
	writeProjectFile(t, filepath.Join(project, "vmake.json"), `{"modules":{"vendor/sdk":"*"}}`)
	const missing = "VMAKE_E_SOURCE_REQUIRED"
	inspectWithoutChanges(t, root, missing)
	const origin = "https://example.invalid/{name}.git"
	writeProjectFile(t, filepath.Join(state, "repos", "vendor", "repo.json"), `{"type":"native","url":"`+origin+`"}`)
	// Only git's local HEAD is needed. The synthetic executable and marker
	// avoid a real repository, credentials, and any network dependency.
	const head = "1234567890123456789012345678901234567890"
	bin := t.TempDir()
	writeCompilerProbe(t, bin, "git", head)
	t.Setenv("PATH", bin)
	inspectWithoutChanges(t, root, missing)
	writeProjectFile(t, filepath.Join(project, ".vmake", "vmake.lock"), `{"lockfileVersion":2,"containers":{"vendor/sdk":{"source":"native","commit":"`+head+`"}}}`)
	inspectWithoutChanges(t, root, missing)
	tree := filepath.Join(project, ".vmake_deps", "src", "vendor", "sdk")
	writeProjectFile(t, filepath.Join(tree, "src", ".git"), "fixture")
	record := func(url, commit string) {
		writeProjectFile(t, filepath.Join(tree, "state.json"), fmt.Sprintf(`{"urls":[%q],"commit":%q}`, url, commit))
	}
	const url = "https://example.invalid/sdk.git"
	record("other", head)
	inspectWithoutChanges(t, root, missing)
	record(url, strings.Repeat("f", 40))
	inspectWithoutChanges(t, root, missing)
	record(url, head)
	inspectWithoutChanges(t, root, missing)
	writeProjectFile(t, filepath.Join(tree, "src", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) { p.SetDescription("existing native module") }`)
	untrusted := inspectWithoutChanges(t, root, "VMAKE_E_INSPECT", "--yes")
	if !strings.Contains(untrusted.Diagnostics[0].Message, "not trusted") {
		t.Fatal(untrusted.Diagnostics)
	}
	if _, stderr, exit := runCLI(t, project, state, nil, "repo", "trust", "vendor", "--url", origin); exit != 0 {
		t.Fatal(stderr)
	}
	doc := inspectWithoutChanges(t, root, "")
	if pkg := inspectPackageNamed(t, doc.Data, "vendor/sdk"); pkg.Description != "existing native module" || pkg.Commit != head {
		t.Fatalf("materialized dependency not reported: %+v", pkg)
	}
}

func TestInspectReadOnlyRegistry(t *testing.T) {
	root := canonicalTempDir(t)
	project, state := filepath.Join(root, "project"), filepath.Join(root, "state")
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) { p.AddRequires("vendor/lib") }`)
	writeProjectFile(t, filepath.Join(project, "vmake.json"), `{"modules":{"vendor":"*"}}`)
	inspectWithoutChanges(t, root, "VMAKE_E_SOURCE_REQUIRED")
	bin := t.TempDir()
	writeCompilerProbe(t, bin, "git", "fixture")
	t.Setenv("PATH", bin)
	writeProjectFile(t, filepath.Join(state, "repos", "vendor", "packages", "l", "lib", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) { p.SetGit("https://example.invalid/lib.git") }`)
	inspectWithoutChanges(t, root, "VMAKE_E_INSPECT", "--yes")
	if _, stderr, exit := runCLI(t, project, state, nil, "repo", "trust", "vendor", "--url", "fixture"); exit != 0 {
		t.Fatal(stderr)
	}
	doc := inspectWithoutChanges(t, root, "")
	if len(doc.Diagnostics) != 1 || doc.Diagnostics[0].Code != "VMAKE_W_SOURCE_MISSING" || doc.Diagnostics[0].Package != "vendor/lib" {
		t.Fatalf("absent optional source should be a warning: %+v", doc.Diagnostics)
	}
}

func TestInspectReadOnlyExtensionDefinitions(t *testing.T) {
	root := canonicalTempDir(t)
	project, state := filepath.Join(root, "project"), filepath.Join(root, "state")
	repo := filepath.Join(state, "extensions", "fixture")
	writeExtensionLoader(t, repo)
	writeHealthyDefinition(t, filepath.Join(repo, "custom", "toolchain.json"), "custom")
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.SetCompilerIndependent(true) })
}`)
	if _, stderr, exit := runCLI(t, project, state, nil, "ext", "trust", "fixture"); exit != 0 {
		t.Fatal(stderr)
	}
	before := inspectTree(t, root)
	stdout, stderr, code := runSubprocess(t, root, state, []string{"VMAKE_TRUST_ALL=0"},
		"-C", project, "inspect", "-s", "toolchain=custom", "--no-targets=true")
	if code != 0 || strings.Contains(stdout+stderr, "PLUGIN_EXECUTED") || !maps.Equal(before, inspectTree(t, root)) {
		t.Fatalf("read-only extension load: exit %d\n%s\n%s", code, stdout, stderr)
	}
	doc := decodeInspectEnvelope(t, stdout)
	if doc.Data == nil || doc.Data.Toolchain != "custom" {
		t.Fatalf("static toolchain not loaded: %+v", doc)
	}
	if pkg := inspectPackageNamed(t, doc.Data, "//"); pkg.BuildKey != "" || pkg.BuildDir != "" || pkg.SourceDir == "" {
		t.Fatalf("layout depends on skipped plugin flags: %+v", pkg)
	}
	writeExtensionFile(t, filepath.Join(repo, "loader", "plugin.json"), `{"name":"test-extension-loader","entry":"main.go","enabled":false}`)
	stdout, stderr, code = runSubprocess(t, root, state, []string{"VMAKE_TRUST_ALL=0"},
		"-C", project, "inspect", "-s", "toolchain=custom", "--no-targets")
	if code != 0 {
		t.Fatal(stderr)
	}
	if pkg := inspectPackageNamed(t, decodeInspectEnvelope(t, stdout).Data, "//"); pkg.BuildKey == "" || pkg.BuildDir == "" {
		t.Fatalf("disabled plugin should not hide a known layout: %+v", pkg)
	}
}
