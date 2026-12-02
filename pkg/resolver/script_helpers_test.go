package resolver

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/spock2300/vmake/pkg/repo"
)

func newScriptHelperTestResolver(t *testing.T, bareDir string) *Resolver {
	t.Helper()
	reposDir, depsDir, cacheDir := canonicalTempDir(t), canonicalTempDir(t), canonicalTempDir(t)
	mgr := repo.NewRepoManager(reposDir)
	template := filepath.ToSlash(bareDir) + "/{name}.git"
	if err := mgr.AddNative("testnative", template); err != nil {
		t.Fatal(err)
	}
	r := newTrustedTestResolver(mgr, depsDir)
	r.SetSourceManager(repo.NewSourceManager(depsDir, cacheDir))
	t.Cleanup(r.Close)
	return r
}

func TestResolveCrossContainerScriptHelperOnDemandAndTransitive(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	base := canonicalTempDir(t)

	// Container C: pure script helper container with root export "."
	sdkCWork := filepath.Join(base, "work-sdkc")
	writeProjectFiles(t, sdkCWork, map[string]string{
		"vmake.json": `{
			"script": {
				"module": "sdkc",
				"root": ".",
				"exports": ["."]
			}
		}`,
		"root.go": `package sdkc
func Suffix() string { return "FROM_C" }
`,
	})
	sdkCBare := filepath.Join(base, "sdkc.git")
	initBareTaggedRepo(t, sdkCWork, sdkCBare, "v1.0.0")

	// Container B: exports buildlib/pub which imports private internal helper + sdkc
	sdkBWork := filepath.Join(base, "work-sdkb")
	writeProjectFiles(t, sdkBWork, map[string]string{
		"vmake.json": `{
			"modules": {"testnative/sdkc": ">=1.0.0"},
			"script": {
				"module": "sdkb",
				"root": ".",
				"exports": ["buildlib/pub"],
				"imports": ["testnative/sdkc"]
			}
		}`,
		"buildlib/internal/priv/priv.go": `package priv
func Prefix() string { return "FROM_B_PRIV" }
`,
		"buildlib/pub/pub.go": `package pub
import (
	"sdkb/buildlib/internal/priv"
	"sdkc"
)
func Flag() string { return "-D" + priv.Prefix() + "_" + sdkc.Suffix() }
`,
	})
	sdkBBare := filepath.Join(base, "sdkb.git")
	initBareTaggedRepo(t, sdkBWork, sdkBBare, "v1.0.0")

	// Unused container D: declared in modules + script.imports, but NOT imported by build.go
	// Pointing to a nonexistent repo URL or missing module verifies on-demand pre-resolution
	// does NOT resolve it when build.go has no external imports.
	t.Run("resolves transitive script helpers and executes build.go", func(t *testing.T) {
		r := newScriptHelperTestResolver(t, base)

		project := canonicalTempDir(t)
		writeProjectFiles(t, project, map[string]string{
			"vmake.json": `{
				"roots": ["//"],
				"modules": {"testnative/sdkb": ">=1.0.0"},
				"script": {"imports": ["testnative/sdkb"]}
			}`,
			"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"sdkb/buildlib/pub"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddCFlags(pub.Flag())
	})
}
`,
		})

		if err := r.ResolveProject(project, nil); err != nil {
			t.Fatalf("ResolveProject failed: %v", err)
		}
		if r.Graph().Containers["testnative/sdkb"] == nil {
			t.Fatal("expected testnative/sdkb container to be resolved")
		}
		if r.Graph().Containers["testnative/sdkc"] == nil {
			t.Fatal("expected transitive testnative/sdkc container to be resolved")
		}
	})

	t.Run("no pre-resolution when build.go has no external imports", func(t *testing.T) {
		r := newScriptHelperTestResolver(t, base)

		project := canonicalTempDir(t)
		writeProjectFiles(t, project, map[string]string{
			"vmake.json": `{
				"roots": ["//"],
				"modules": {"testnative/does_not_exist": ">=1.0.0"},
				"script": {"imports": ["testnative/does_not_exist"]}
			}`,
			"build.go": emptyPackageMain,
		})

		if err := r.ResolveProject(project, nil); err != nil {
			t.Fatalf("ResolveProject should not pre-resolve unused script.imports: %v", err)
		}
		if r.Graph().Containers["testnative/does_not_exist"] != nil {
			t.Fatal("unused script.imports container must not be resolved")
		}
	})

	t.Run("direct import of private helper rejected", func(t *testing.T) {
		r := newScriptHelperTestResolver(t, base)

		project := canonicalTempDir(t)
		writeProjectFiles(t, project, map[string]string{
			"vmake.json": `{
				"roots": ["//"],
				"modules": {"testnative/sdkb": ">=1.0.0"},
				"script": {"imports": ["testnative/sdkb"]}
			}`,
			"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"sdkb/buildlib/internal/priv"
)
func Main(p *api.Package) { _ = priv.Prefix() }
`,
		})

		if err := r.ResolveProject(project, nil); err == nil {
			t.Fatal("expected private helper import to fail")
		}
	})
}

func TestResolveScriptHelperDiamondConstraintTightening(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	base := canonicalTempDir(t)

	// Helper container with v1.0.0, v1.2.0, v1.5.0
	helperWork := filepath.Join(base, "work-helper")
	helperBare := filepath.Join(base, "helper.git")
	writeProjectFiles(t, helperWork, map[string]string{
		"vmake.json": `{"script": {"module": "sharedhelper", "root": ".", "exports": ["ver"]}}`,
		"ver/ver.go": "package ver\nfunc Tag() string { return \"1.0.0\" }\n",
	})
	gitCmd(t, helperWork, "init", "-q", "-b", "master")
	gitCmd(t, helperWork, "config", "user.email", "test@example.com")
	gitCmd(t, helperWork, "config", "user.name", "test")
	gitCmd(t, helperWork, "add", "-A")
	gitCmd(t, helperWork, "commit", "-q", "-m", "v1.0.0")
	gitCmd(t, helperWork, "tag", "v1.0.0")

	writeProjectFiles(t, helperWork, map[string]string{
		"ver/ver.go": "package ver\nfunc Tag() string { return \"1.2.0\" }\n",
	})
	gitCmd(t, helperWork, "add", "-A")
	gitCmd(t, helperWork, "commit", "-q", "-m", "v1.2.0")
	gitCmd(t, helperWork, "tag", "v1.2.0")

	writeProjectFiles(t, helperWork, map[string]string{
		"ver/ver.go": "package ver\nfunc Tag() string { return \"1.5.0\" }\n",
	})
	gitCmd(t, helperWork, "add", "-A")
	gitCmd(t, helperWork, "commit", "-q", "-m", "v1.5.0")
	gitCmd(t, helperWork, "tag", "v1.5.0")

	gitCmd(t, helperWork, "clone", "-q", "--bare", ".", helperBare)

	// mod_a requires testnative/helper >=1.0.0 via script.imports (initially picks 1.5.0)
	// mod_b requires testnative/helper <1.5.0 via script.imports (forces restart -> 1.2.0)
	for _, m := range []struct {
		name       string
		constraint string
	}{
		{"mod_a", ">=1.0.0"},
		{"mod_b", "<1.5.0"},
	} {
		manifest, err := json.Marshal(map[string]any{
			"modules": map[string]string{"testnative/helper": m.constraint},
			"script":  map[string]any{"imports": []string{"testnative/helper"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		writeTaggedNativeModule(t, filepath.Join(base, m.name+".git"), map[string]string{
			"vmake.json": string(manifest),
			"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"sharedhelper/ver"
)
func Main(p *api.Package) {
	_ = ver.Tag()
}
`,
		}, "v1.0.0")
	}

	r := newScriptHelperTestResolver(t, base)

	project := writeLocalProject(t,
		map[string]string{"testnative/mod_a": ">=1.0.0", "testnative/mod_b": ">=1.0.0"},
		nil,
		"testnative/mod_a", "testnative/mod_b",
	)
	if err := r.ResolveProject(project, nil); err != nil {
		t.Fatalf("ResolveProject diamond script helper failed: %v", err)
	}
	hc := r.Graph().Containers["testnative/helper"]
	if hc == nil || hc.Version != "1.2.0" {
		t.Fatalf("helper container = %+v, want version 1.2.0", hc)
	}
}

func initBareTaggedRepo(t *testing.T, work, bare, tag string) {
	t.Helper()
	gitCmd(t, work, "init", "-q", "-b", "master")
	gitCmd(t, work, "config", "user.email", "test@example.com")
	gitCmd(t, work, "config", "user.name", "test")
	gitCmd(t, work, "add", "-A")
	gitCmd(t, work, "commit", "-q", "-m", tag)
	gitCmd(t, work, "tag", tag)
	gitCmd(t, work, "clone", "-q", "--bare", ".", bare)
}

func TestResolveScriptHelperConstraintRestartCap(t *testing.T) {
	if maxConstraintRestarts <= 0 {
		t.Fatalf("maxConstraintRestarts = %d, want positive cap", maxConstraintRestarts)
	}
}
