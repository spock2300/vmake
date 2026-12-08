package buildscript

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func TestScriptDigestCommentAndFormattingStability(t *testing.T) {
	loadDigest := func(t *testing.T, buildGo string) string {
		t.Helper()
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"build.go": buildGo,
		})
		pkg, err := LoadBuildScript(Source{
			Name:      "//",
			Path:      filepath.Join(dir, "build.go"),
			Dir:       dir,
			Origin:    api.SourceLocal,
			Container: api.LocalContainerID,
		})
		if err != nil {
			t.Fatalf("LoadBuildScript: %v", err)
		}
		digest := api.BindPackageInfo(pkg).ScriptDigest
		if digest == "" {
			t.Fatal("expected non-empty ScriptDigest")
		}
		return digest
	}

	base := loadDigest(t, `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		x := 1 + 2
		_ = x
	})
}
`)

	withCommentsAndBlanks := loadDigest(t, `// top file comment
package main

import "github.com/spock2300/vmake/pkg/api" // inline comment

/* block comment
   spanning lines */
func Main(p *api.Package) {


	p.OnBuild(func(ctx *api.BuildContext) {
		// inside callback
		x:=1+2


		_ = x // trailing
	})
}
`)
	if base != withCommentsAndBlanks {
		t.Fatalf("ScriptDigest changed on comment/blank-line/formatting edit: %q vs %q", base, withCommentsAndBlanks)
	}

	logicChanged := loadDigest(t, `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		x := 1 + 3
		_ = x
	})
}
`)
	if base == logicChanged {
		t.Fatalf("ScriptDigest did not change on logic edit: both %q", base)
	}
}

func TestScriptDigestIncludesTransitiveHelpersAndExcludesUnimported(t *testing.T) {
	base := t.TempDir()
	sdkC := filepath.Join(base, "sdkC")
	sdkB := filepath.Join(base, "sdkB")
	app := filepath.Join(base, "app")

	otherOS := "windows"
	if runtime.GOOS == "windows" {
		otherOS = "linux"
	}

	writeFiles(t, sdkC, map[string]string{
		"root.go":        "package sdkc\nfunc Tag() string { return \"C1\" }\n",
		"unused_test.go": "package sdkc\nimport \"testing\"\nfunc TestX(t *testing.T) {}\n",
	})
	writeFiles(t, sdkB, map[string]string{
		"buildlib/internal/priv/priv.go": "package priv\nfunc Secret() string { return \"P1\" }\n",
		"buildlib/pub/pub.go": `package pub
import (
	"sdkb/buildlib/internal/priv"
	"sdkc"
)
func Val() string { return priv.Secret() + sdkc.Tag() }
`,
		"buildlib/pub/other_os.go": "//go:build " + otherOS + "\n\npackage pub\nfunc Other() string { return \"X\" }\n",
		"buildlib/unused/unused.go": "package unused\nfunc Unused() string { return \"U1\" }\n",
	})
	writeFiles(t, app, map[string]string{
		"localhelp/h.go":      "package localhelp\nfunc H() string { return \"L1\" }\n",
		"localunused/u.go":    "package localunused\nfunc U() string { return \"LU1\" }\n",
		"build_other_os.go":   "//go:build " + otherOS + "\n\npackage main\nfunc Ignored() {}\n",
		"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"myapp/localhelp"
	"sdkb/buildlib/pub"
)
func Main(p *api.Package) {
	_ = localhelp.H()
	_ = pub.Val()
}
`,
	})

	load := func() string {
		t.Helper()
		src := Source{
			Name:      "//",
			Path:      filepath.Join(app, "build.go"),
			Dir:       app,
			Origin:    api.SourceLocal,
			Container: api.LocalContainerID,
			Script: ScriptOptions{
				ProjectDir: app,
				ModulePath: "myapp",
				ModuleRoot: app,
				ContainerModules: map[string]ScriptModuleInfo{
					api.LocalContainerID: makeContainerModule(api.LocalContainerID, "myapp", app, nil, []string{"acme/sdkb"}),
					"acme/sdkb":          makeContainerModule("acme/sdkb", "sdkb", sdkB, []string{"buildlib/pub"}, []string{"acme/sdkc"}),
					"acme/sdkc":          makeContainerModule("acme/sdkc", "sdkc", sdkC, []string{"."}, nil),
				},
			},
		}
		pkg, err := LoadBuildScript(src)
		if err != nil {
			t.Fatalf("LoadBuildScript: %v", err)
		}
		return api.BindPackageInfo(pkg).ScriptDigest
	}

	d0 := load()
	if d0 == "" {
		t.Fatal("expected non-empty digest")
	}

	// Editing unimported helpers, test files, or non-host-platform files must not change ScriptDigest.
	if err := os.WriteFile(filepath.Join(app, "localunused", "u.go"), []byte("package localunused\nfunc U() string { return \"LU2\" }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sdkB, "buildlib", "unused", "unused.go"), []byte("package unused\nfunc Unused() string { return \"U2\" }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sdkC, "unused_test.go"), []byte("package sdkc\nimport \"testing\"\nfunc TestY(t *testing.T) {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sdkB, "buildlib", "pub", "other_os.go"), []byte("//go:build "+otherOS+"\n\npackage pub\nfunc Other() string { return \"Y\" }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "build_other_os.go"), []byte("//go:build "+otherOS+"\n\npackage main\nfunc Ignored2() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if d := load(); d != d0 {
		t.Fatalf("digest changed on unimported/test/non-host edit: %q vs %q", d0, d)
	}

	// Comment-only edit in transitive cross-container helper must not change ScriptDigest.
	if err := os.WriteFile(filepath.Join(sdkC, "root.go"), []byte("// comment\npackage sdkc\n\nfunc Tag() string { return \"C1\" }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if d := load(); d != d0 {
		t.Fatalf("digest changed on comment-only edit in transitive helper: %q vs %q", d0, d)
	}

	// Logic edit in same-container helper must change ScriptDigest.
	if err := os.WriteFile(filepath.Join(app, "localhelp", "h.go"), []byte("package localhelp\nfunc H() string { return \"L2\" }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	d1 := load()
	if d1 == d0 {
		t.Fatal("digest did not change on same-container helper logic edit")
	}

	// Logic edit in transitive private helper inside external container must change ScriptDigest.
	if err := os.WriteFile(filepath.Join(sdkB, "buildlib", "internal", "priv", "priv.go"), []byte("package priv\nfunc Secret() string { return \"P2\" }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	d2 := load()
	if d2 == d1 {
		t.Fatal("digest did not change on transitive private helper logic edit")
	}

	// Logic edit in transitive external container root helper must change ScriptDigest.
	if err := os.WriteFile(filepath.Join(sdkC, "root.go"), []byte("package sdkc\nfunc Tag() string { return \"C2\" }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	d3 := load()
	if d3 == d2 {
		t.Fatal("digest did not change on transitive external helper logic edit")
	}
}
