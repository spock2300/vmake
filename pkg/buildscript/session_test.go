package buildscript

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func TestDynamicWhitelistModuleFSEmptyReturnsNotExist(t *testing.T) {
	var d dynamicWhitelistModuleFS
	if _, err := d.Stat("/any"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Stat err = %v, want ErrNotExist", err)
	}
	if _, err := d.ReadDir("/any"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ReadDir err = %v, want ErrNotExist", err)
	}
	if _, err := d.ReadFile("/any"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ReadFile err = %v, want ErrNotExist", err)
	}
	if _, err := d.Open("/any"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Open err = %v, want ErrNotExist", err)
	}
}

func TestSessionIsolatesConflictingModuleShardsAndRetiresFailedShard(t *testing.T) {
	base := t.TempDir()
	sdk1 := filepath.Join(base, "sdk1")
	sdk2 := filepath.Join(base, "sdk2")
	app1 := filepath.Join(base, "app1")
	app2 := filepath.Join(base, "app2")
	bad := filepath.Join(base, "bad")
	nonMain := filepath.Join(base, "nonmain")

	writeFiles(t, sdk1, map[string]string{
		"lib/lib.go": "package lib\nfunc Val() string { return \"FROM_SDK1\" }\n",
	})
	writeFiles(t, sdk2, map[string]string{
		"lib/lib.go": "package lib\nfunc Val() string { return \"FROM_SDK2\" }\n",
	})
	scriptBody := `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"shared/mod/lib"
)
func Main(p *api.Package) { p.SetDescription(lib.Val()) }
`
	writeFiles(t, app1, map[string]string{"build.go": scriptBody})
	writeFiles(t, app2, map[string]string{"build.go": scriptBody})
	writeFiles(t, bad, map[string]string{
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
var broken int = "not-an-int"
func Main(p *api.Package) {}
`,
	})
	writeFiles(t, nonMain, map[string]string{
		"build.go": `package custompkg
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}
`,
	})

	var nilSess *Session
	if hasExt, err := nilSess.HasUnresolvedExternalImports(app1, "", ""); err != nil || !hasExt {
		t.Fatalf("nil Session HasUnresolvedExternalImports = (%v, %v), want (true, nil)", hasExt, err)
	}
	nilSess.ReleaseLoadCaches()

	sess := NewSession()

	// 1. Load app1 mounting acme/sdk1 under "shared/mod"
	src1 := Source{
		Name:      "//app1",
		Dir:       app1,
		Container: api.LocalContainerID,
		Script: ScriptOptions{
			ProjectDir: app1,
			ContainerModules: map[string]ScriptModuleInfo{
				api.LocalContainerID: makeContainerModule(api.LocalContainerID, "", app1, nil, []string{"acme/sdk1"}),
				"acme/sdk1":          makeContainerModule("acme/sdk1", "shared/mod", sdk1, []string{"lib"}, nil),
			},
		},
	}
	pkg1, err := sess.Load(&src1, nil)
	if err != nil {
		t.Fatalf("sess.Load(src1): %v", err)
	}
	if got := api.BindPackageDescription(pkg1); got != "FROM_SDK1" {
		t.Fatalf("pkg1 description = %q, want FROM_SDK1", got)
	}

	// 2. Load app2 mounting acme/sdk2 under colliding "shared/mod" -> must allocate a separate shard
	src2 := Source{
		Name:      "//app2",
		Dir:       app2,
		Container: api.LocalContainerID,
		Script: ScriptOptions{
			ProjectDir: app2,
			ContainerModules: map[string]ScriptModuleInfo{
				api.LocalContainerID: makeContainerModule(api.LocalContainerID, "", app2, nil, []string{"acme/sdk2"}),
				"acme/sdk2":          makeContainerModule("acme/sdk2", "shared/mod", sdk2, []string{"lib"}, nil),
			},
		},
	}
	pkg2, err := sess.Load(&src2, nil)
	if err != nil {
		t.Fatalf("sess.Load(src2): %v", err)
	}
	if got := api.BindPackageDescription(pkg2); got != "FROM_SDK2" {
		t.Fatalf("pkg2 description = %q, want FROM_SDK2 (must not reuse sdk1 shard)", got)
	}

	// 3. Same container ID with rotated ModuleRoot must also isolate into a new shard
	srcRotated := Source{
		Name:      "//app1-rotated",
		Dir:       app1,
		Container: api.LocalContainerID,
		Script: ScriptOptions{
			ProjectDir: app1,
			ContainerModules: map[string]ScriptModuleInfo{
				api.LocalContainerID: makeContainerModule(api.LocalContainerID, "", app1, nil, []string{"acme/sdk1"}),
				"acme/sdk1":          makeContainerModule("acme/sdk1", "shared/mod", sdk2, []string{"lib"}, nil),
			},
		},
	}
	pkgRot, err := sess.Load(&srcRotated, nil)
	if err != nil {
		t.Fatalf("sess.Load(srcRotated): %v", err)
	}
	if got := api.BindPackageDescription(pkgRot); got != "FROM_SDK2" {
		t.Fatalf("pkgRot description = %q, want FROM_SDK2", got)
	}

	// 4. Failed EvalSource retires shard without breaking subsequent loads
	if _, err := sess.Load(&Source{Name: "//bad", Dir: bad}, nil); err == nil {
		t.Fatal("expected compile failure on //bad")
	}
	pkgAfterFail, err := sess.Load(&src1, nil)
	if err != nil {
		t.Fatalf("sess.Load after failed script: %v", err)
	}
	if got := api.BindPackageDescription(pkgAfterFail); got != "FROM_SDK1" {
		t.Fatalf("pkgAfterFail description = %q, want FROM_SDK1", got)
	}

	// 5. Non-main package in build.go fails with ErrNoEntryPoint BEFORE running init()
	nonMainMarker := filepath.Join(base, "nonmain-init-ran")
	writeFiles(t, nonMain, map[string]string{
		"build.go": `package custompkg
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func init() { _ = os.WriteFile(` + "`" + filepath.ToSlash(nonMainMarker) + "`" + `, []byte("bad"), 0644) }
func Main(p *api.Package) {}
`,
	})
	if _, err := sess.Load(&Source{Name: "//nonmain", Dir: nonMain}, nil); !errors.Is(err, ErrNoEntryPoint) {
		t.Fatalf("non-main build.go err = %v, want ErrNoEntryPoint", err)
	}
	if _, statErr := os.Stat(nonMainMarker); statErr == nil {
		t.Fatal("non-main build.go executed init() inside shared shard")
	}

	// 6. Mixed package clauses in one directory are rejected
	mixed := filepath.Join(base, "mixed")
	writeFiles(t, mixed, map[string]string{
		"a.go":     "package foo\nfunc X() int { return 1 }\n",
		"build.go": "package main\nimport \"github.com/spock2300/vmake/pkg/api\"\nfunc Main(p *api.Package) {}\n",
	})
	if _, err := sess.Load(&Source{Name: "//mixed", Dir: mixed}, nil); err == nil || !strings.Contains(err.Error(), "found packages") {
		t.Fatalf("mixed package dir err = %v, want mixed package rejection", err)
	}

	// 7. Entry scripts are NOT injected into universe scope (__vmake_script_N is inaccessible)
	probe := filepath.Join(base, "probe")
	writeFiles(t, probe, map[string]string{
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) { __vmake_script_1.Main(p) }
`,
	})
	if _, err := sess.Load(&Source{Name: "//probe", Dir: probe}, nil); err == nil {
		t.Fatal("expected cross-script __vmake_script_1 universe reference to fail")
	}

	// 8. Unused own script.module does not falsely conflict with imported external script.module
	unusedOwn := filepath.Join(base, "unused-own")
	writeFiles(t, unusedOwn, map[string]string{
		"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"shared/mod/lib"
)
func Main(p *api.Package) { p.SetDescription(lib.Val()) }
`,
	})
	srcUnusedOwn := Source{
		Name:      "//unused-own",
		Dir:       unusedOwn,
		Container: api.LocalContainerID,
		Script: ScriptOptions{
			ProjectDir: unusedOwn,
			ModulePath: "shared/mod/app",
			ModuleRoot: unusedOwn,
			ContainerModules: map[string]ScriptModuleInfo{
				api.LocalContainerID: makeContainerModule(api.LocalContainerID, "shared/mod/app", unusedOwn, nil, []string{"acme/sdk1"}),
				"acme/sdk1":          makeContainerModule("acme/sdk1", "shared/mod", sdk1, []string{"lib"}, nil),
			},
		},
	}
	pkgUnusedOwn, err := sess.Load(&srcUnusedOwn, nil)
	if err != nil {
		t.Fatalf("unused own overlapping module failed: %v", err)
	}
	if got := api.BindPackageDescription(pkgUnusedOwn); got != "FROM_SDK1" {
		t.Fatalf("pkgUnusedOwn description = %q, want FROM_SDK1", got)
	}

	sess.ReleaseLoadCaches()
}

func TestSessionReadOnlyNestedCallbacksRestoreOuterRecipeDir(t *testing.T) {
	base := t.TempDir()
	dirA := filepath.Join(base, "pkgA")
	dirB := filepath.Join(base, "pkgB")
	scriptA := `package main
import (
	"os"
	"strings"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		_, _ = ctx.TargetMeta("@b://b:t", "nested")
		raw, err := os.ReadFile("who.txt")
		if err != nil {
			panic(err)
		}
		wd, err := os.Getwd()
		if err != nil {
			panic(err)
		}
		ctx.Target("t").SetKind(api.TargetBinary).AddCFlags(strings.TrimSpace(string(raw)) + "@" + wd)
	})
}
`
	scriptB := `package main
import (
	"os"
	"strings"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		raw, err := os.ReadFile("who.txt")
		if err != nil {
			panic(err)
		}
		wd, err := os.Getwd()
		if err != nil {
			panic(err)
		}
		ctx.Target("t").SetKind(api.TargetBinary).AddCFlags(strings.TrimSpace(string(raw)) + "@" + wd)
	})
}
`
	writeFiles(t, dirA, map[string]string{"who.txt": "A\n", "build.go": scriptA})
	writeFiles(t, dirB, map[string]string{"who.txt": "B\n", "build.go": scriptB})

	sess := NewSession()
	pkgA, err := sess.Inspect(&Source{Name: "//a", Dir: dirA}, nil)
	if err != nil {
		t.Fatalf("Inspect(pkgA): %v", err)
	}
	pkgB, err := sess.Inspect(&Source{Name: "//b", Dir: dirB}, nil)
	if err != nil {
		t.Fatalf("Inspect(pkgB): %v", err)
	}

	nestedRan := false
	resA, err := api.BindEvalBuild(api.BindBuildInput{
		WorkDir: dirA,
		Facts:   testBuildFacts(t, pkgA, "//a", dirA),
		Callbacks: api.BindBuildCallbacks{
			TargetMeta: func(_ *api.BuildContext, _, _ string) (any, bool, error) {
				nestedRan = true
				resB, err := api.BindEvalBuild(api.BindBuildInput{WorkDir: dirB, Facts: testBuildFacts(t, pkgB, "//b", dirB)})
				if err != nil {
					return nil, false, err
				}
				wantB := "B@" + dirB
				if got := resB.Targets["t"].CFlags(); len(got) != 1 || got[0] != wantB {
					t.Errorf("nested pkgB flags = %v, want [%s]", got, wantB)
				}
				return "ok", true, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("pkgA BindEvalBuild: %v", err)
	}
	if !nestedRan {
		t.Fatal("nested TargetMeta callback did not run")
	}
	wantA := "A@" + dirA
	if got := resA.Targets["t"].CFlags(); len(got) != 1 || got[0] != wantA {
		t.Fatalf("pkgA flags = %v, want [%s]", got, wantA)
	}
}
