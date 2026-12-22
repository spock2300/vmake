package main

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/spock2300/vmake/pkg/pipeline"
)

func assertPathModuleStatusCommit(t *testing.T, appDir, state, head string) {
	t.Helper()
	stdout, stderr, code := runCLI(t, appDir, state, nil, "deps", "status", "--json")
	if code != 0 {
		t.Fatalf("deps status exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	var env depsStatusEnvelope
	if err := json.Unmarshal([]byte(stripTrustAllWarningOutput(stdout)), &env); err != nil {
		t.Fatalf("decode deps status: %v\n%s", err, stdout)
	}
	for _, pkg := range env.Packages {
		if pkg.Name != "example/sdk" {
			continue
		}
		if pkg.Source != "path" || pkg.State != "path" || !pkg.Materialized {
			t.Fatalf("path module status = %+v", pkg)
		}
		if pkg.Commit != head {
			t.Fatalf("path module commit = %q, want %q", pkg.Commit, head)
		}
		return
	}
	t.Fatalf("example/sdk missing from deps status: %+v", env.Packages)
}

func assertPathModuleInspectCommit(t *testing.T, appDir, state, head string) {
	t.Helper()
	stdout, stderr, code := runCLI(t, appDir, state, nil, "inspect", "--no-targets")
	if code != 0 {
		t.Fatalf("inspect --no-targets exit=%d stderr=%q", code, stderr)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if envelope.Status != "ok" || envelope.Data == nil {
		t.Fatalf("inspect envelope = %+v", envelope)
	}
	for _, c := range envelope.Data.Containers {
		if c.ID == "example/sdk" {
			if c.Commit != head {
				t.Fatalf("inspect container commit = %q, want %q", c.Commit, head)
			}
			goto packages
		}
	}
	t.Fatalf("example/sdk container missing from inspect: %+v", envelope.Data.Containers)
packages:
	for _, pkg := range envelope.Data.Packages {
		if pkg.Name == "example/sdk/core" {
			if pkg.Commit != head {
				t.Fatalf("inspect package commit = %q, want %q", pkg.Commit, head)
			}
			return
		}
	}
	t.Fatalf("example/sdk/core missing from inspect: %+v", envelope.Data.Packages)
}

func TestExternalPathModuleCommitPropagatesToDepsInspectAndBuild(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	root := canonicalTempDir(t)
	appDir := filepath.Join(root, "app")
	sdkDir := filepath.Join(root, "sdk")
	head := createDepsTestGitRepo(t, sdkDir, map[string]string{
		"vmake.json": `{"exports": {"core": "//core"}}`,
		"core/build.go": `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("core").SetKind(api.TargetVoid)
	})
}
`,
	}, "")
	writeExtensionFile(t, filepath.Join(appDir, "vmake.json"), `{
  "roots": ["//firmware"],
  "modules": {"example/sdk": {"path": "../sdk"}}
}`)
	writeExtensionFile(t, filepath.Join(appDir, "firmware", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("example/sdk/core")
}
`)
	state := filepath.Join(root, "state")

	assertPathModuleStatusCommit(t, appDir, state, head)
	assertPathModuleInspectCommit(t, appDir, state, head)

	stdout, stderr, code := runCLI(t, appDir, state, nil, "build", "-i")
	if code != 0 {
		t.Fatalf("build -i exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	assertPathModuleStatusCommit(t, appDir, state, head)
	assertPathModuleInspectCommit(t, appDir, state, head)

	mf, err := pipeline.LoadInstallManifest(filepath.Join(appDir, "install", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range mf.Packages {
		if entry.Name != "example/sdk" {
			continue
		}
		found = true
		if entry.Ref != head {
			t.Fatalf("install manifest path module ref = %q, want %q", entry.Ref, head)
		}
		if entry.Path != "../sdk" {
			t.Fatalf("install manifest path module path = %q, want ../sdk", entry.Path)
		}
	}
	if !found {
		t.Fatalf("example/sdk missing from install manifest: %+v", mf.Packages)
	}

	controlApp := filepath.Join(root, "app-control")
	writeExtensionFile(t, filepath.Join(controlApp, "vmake.json"), `{
  "roots": ["//firmware"],
  "repos": {"example": {"native": "`+filepath.ToSlash(root)+`/{name}"}},
  "modules": {"example/sdk": ">=1.0.0"}
}`)
	writeExtensionFile(t, filepath.Join(controlApp, "firmware", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("example/sdk/core")
}
`)
	controlState := filepath.Join(root, "control-state")
	if _, stderr, code := runCLI(t, controlApp, controlState, nil, "pkg", "link", "example/sdk", "../sdk"); code != 0 {
		t.Fatalf("pkg link exit=%d stderr=%q", code, stderr)
	}
	statusOut, stderr, code := runCLI(t, controlApp, controlState, nil, "deps", "status", "--json")
	if code != 0 {
		t.Fatalf("control deps status exit=%d stderr=%q", code, stderr)
	}
	var controlEnv depsStatusEnvelope
	if err := json.Unmarshal([]byte(stripTrustAllWarningOutput(statusOut)), &controlEnv); err != nil {
		t.Fatalf("decode control deps status: %v\n%s", err, statusOut)
	}
	for _, pkg := range controlEnv.Packages {
		if pkg.Name != "example/sdk" {
			continue
		}
		if pkg.State != "linked" || pkg.Commit != head {
			t.Fatalf("linked control status = %+v, want linked/%s", pkg, head)
		}
		return
	}
	t.Fatalf("linked example/sdk missing from control deps status: %+v", controlEnv.Packages)
}
