package resolver

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/spock2300/vmake/pkg/buildscript"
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

func TestResolveScriptHelperRecordsScriptContainersAndTrustRules(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	base := canonicalTempDir(t)

	// Remote C: pure helper
	sdkCWork := filepath.Join(base, "work-sdkc")
	writeProjectFiles(t, sdkCWork, map[string]string{
		"vmake.json": `{"script": {"module": "sdkc", "root": ".", "exports": ["."]}}`,
		"root.go":    "package sdkc\nfunc Tag() string { return \"C\" }\n",
	})
	initBareTaggedRepo(t, sdkCWork, filepath.Join(base, "sdkc.git"), "v1.0.0")

	// Remote B: imports remote C and also has an embedded remote-declared path container D
	sdkBWork := filepath.Join(base, "work-sdkb")
	writeProjectFiles(t, sdkBWork, map[string]string{
		"vmake.json": `{
			"modules": {
				"testnative/sdkc": ">=1.0.0",
				"testnative/subd": {"path": "./subd"}
			},
			"script": {
				"module": "sdkb",
				"root": ".",
				"exports": ["pub"],
				"imports": ["testnative/sdkc", "testnative/subd"]
			}
		}`,
		"subd/vmake.json": `{"script": {"module": "subd", "root": ".", "exports": ["."]}}`,
		"subd/d.go":       "package subd\nfunc Tag() string { return \"D\" }\n",
		"pub/pub.go":      "package pub\nimport (\n\t\"sdkc\"\n\t\"subd\"\n)\nfunc Tag() string { return sdkc.Tag() + subd.Tag() }\n",
	})
	initBareTaggedRepo(t, sdkBWork, filepath.Join(base, "sdkb.git"), "v1.0.0")

	// Local path helper L (directly declared by local root -> no trust required)
	localHelperDir := filepath.Join(base, "local-helper")
	writeProjectFiles(t, localHelperDir, map[string]string{
		"vmake.json": `{"script": {"module": "lochelper", "root": ".", "exports": ["."]}}`,
		"l.go":       "package lochelper\nfunc Tag() string { return \"L\" }\n",
	})

	t.Run("records direct and transitive imported script containers on PackageNode", func(t *testing.T) {
		r := newScriptHelperTestResolver(t, base)
		var checked []string
		r.SetTrustChecker(func(src buildscript.Source) error {
			checked = append(checked, src.Container)
			return nil
		})

		project := canonicalTempDir(t)
		relLocal, err := filepath.Rel(project, localHelperDir)
		if err != nil {
			t.Fatal(err)
		}
		writeProjectFiles(t, project, map[string]string{
			"vmake.json": `{
				"roots": ["//"],
				"modules": {
					"testnative/sdkb": ">=1.0.0",
					"local/helper": {"path": "` + filepath.ToSlash(relLocal) + `"}
				},
				"script": {"imports": ["testnative/sdkb", "local/helper"]}
			}`,
			"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"sdkb/pub"
	"lochelper"
)
func Main(p *api.Package) {
	_ = pub.Tag()
	_ = lochelper.Tag()
}
`,
		})

		if err := r.ResolveProject(project, nil); err != nil {
			t.Fatalf("ResolveProject failed: %v", err)
		}
		node := r.Graph().Packages["//"]
		if node == nil {
			t.Fatal("missing root package node")
		}
		want := []string{"local/helper", "testnative/sdkb", "testnative/sdkc", "testnative/subd"}
		if len(node.ScriptContainers) != len(want) {
			t.Fatalf("ScriptContainers = %v, want %v", node.ScriptContainers, want)
		}
		for i := range want {
			if node.ScriptContainers[i] != want[i] {
				t.Fatalf("ScriptContainers = %v, want %v", node.ScriptContainers, want)
			}
		}
		// Trust checker must have checked sdkb, sdkc, subd, and NOT local/helper.
		checkedSet := make(map[string]bool)
		for _, c := range checked {
			checkedSet[c] = true
		}
		for _, must := range []string{"testnative/sdkb", "testnative/sdkc", "testnative/subd"} {
			if !checkedSet[must] {
				t.Fatalf("trust checker did not check %s (checked=%v)", must, checked)
			}
		}
		if checkedSet["local/helper"] {
			t.Fatalf("local root path container must not require trust (checked=%v)", checked)
		}
	})

	t.Run("linked pure script helper container bypasses trust", func(t *testing.T) {
		linkedDir := canonicalTempDir(t)
		writeProjectFiles(t, linkedDir, map[string]string{
			"vmake.json": `{"script": {"module": "linkedhelper", "root": ".", "exports": ["."]}}`,
			"h.go":       "package linkedhelper\nfunc Tag() string { return \"LINKED\" }\n",
		})
		gitCmd(t, linkedDir, "init", "-q", "-b", "master")
		gitCmd(t, linkedDir, "config", "user.email", "test@example.com")
		gitCmd(t, linkedDir, "config", "user.name", "test")
		gitCmd(t, linkedDir, "add", "-A")
		gitCmd(t, linkedDir, "commit", "-q", "-m", "init")

		r := newScriptHelperTestResolver(t, base)
		r.SetSourceLinks(map[string]string{"testnative/linked": linkedDir})
		r.SetTrustChecker(func(src buildscript.Source) error {
			t.Fatalf("trust checker must not be called for linked container %s", src.Container)
			return nil
		})

		project := canonicalTempDir(t)
		writeProjectFiles(t, project, map[string]string{
			"vmake.json": `{
				"roots": ["//"],
				"modules": {"testnative/linked": ">=9.9.9"},
				"script": {"imports": ["testnative/linked"]}
			}`,
			"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"linkedhelper"
)
func Main(p *api.Package) { _ = linkedhelper.Tag() }
`,
		})

		if err := r.ResolveProject(project, nil); err != nil {
			t.Fatalf("ResolveProject failed for linked helper: %v", err)
		}
	})
}
