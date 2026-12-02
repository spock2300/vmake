package buildscript

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func makeContainerModule(containerID, modPath, modRoot string, exports, imports []string) ScriptModuleInfo {
	return ScriptModuleInfo{
		ContainerID: containerID,
		ModulePath:  modPath,
		ModuleRoot:  modRoot,
		Exports:     exports,
		Imports:     imports,
	}
}

func TestCrossContainerImportAllowedAndTransitive(t *testing.T) {
	base := t.TempDir()
	sdkC := filepath.Join(base, "sdkC")
	sdkB := filepath.Join(base, "sdkB")
	app := filepath.Join(base, "app")

	writeFiles(t, sdkC, map[string]string{
		"root.go": `package sdkc
func Tag() string { return "C_ROOT" }
`,
	})
	writeFiles(t, sdkB, map[string]string{
		"buildlib/internal/priv/priv.go": `package priv
func Secret() string { return "B_PRIV" }
`,
		"buildlib/pub/pub.go": `package pub
import (
	"sdkb/buildlib/internal/priv"
	"sdkc"
)
func Flags() []string { return []string{"-D" + priv.Secret(), "-D" + sdkc.Tag()} }
`,
	})
	writeFiles(t, app, map[string]string{
		"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"sdkb/buildlib/pub"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddCFlags(pub.Flags())
	})
}
`,
	})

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

	flags := loadTargetFlags(t, src)
	if len(flags) != 2 || flags[0] != "-DB_PRIV" || flags[1] != "-DC_ROOT" {
		t.Fatalf("flags = %v, want [-DB_PRIV -DC_ROOT]", flags)
	}
}

func TestCrossContainerBoundaryEnforcedEvenWithSrcPkgCache(t *testing.T) {
	base := t.TempDir()
	sdkC := filepath.Join(base, "sdkC")
	sdkB := filepath.Join(base, "sdkB")
	app := filepath.Join(base, "app")

	writeFiles(t, sdkC, map[string]string{
		"c/c.go": `package c
func Val() string { return "C" }
`,
	})
	writeFiles(t, sdkB, map[string]string{
		"buildlib/internal/priv/priv.go": `package priv
func Secret() string { return "PRIV" }
`,
		"buildlib/unexported/u.go": `package unexported
func Val() string { return "U" }
`,
		"buildlib/api/api.go": `package api
import (
	"sdkb/buildlib/internal/priv"
	"sdkc/c"
)
func Val() string { return priv.Secret() + c.Val() }
`,
	})

	modules := map[string]ScriptModuleInfo{
		api.LocalContainerID: makeContainerModule(api.LocalContainerID, "myapp", app, nil, []string{"acme/sdkb"}),
		"acme/sdkb":          makeContainerModule("acme/sdkb", "sdkb", sdkB, []string{"buildlib/api"}, []string{"acme/sdkc"}),
		"acme/sdkc":          makeContainerModule("acme/sdkc", "sdkc", sdkC, []string{"c"}, nil),
	}

	t.Run("direct import of transitive private package blocked despite alphabetical srcPkg order", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	sdkapi "sdkb/buildlib/api"
	"sdkb/buildlib/internal/priv"
)
func Main(p *api.Package) {
	_ = sdkapi.Val()
	_ = priv.Secret()
}
`,
		})
		src := Source{
			Name:      "//",
			Path:      filepath.Join(dir, "build.go"),
			Dir:       dir,
			Origin:    api.SourceLocal,
			Container: api.LocalContainerID,
			Script:    ScriptOptions{ProjectDir: dir, ModulePath: "myapp", ModuleRoot: dir, ContainerModules: modules},
		}
		if _, err := LoadBuildScript(src); err == nil {
			t.Fatal("expected direct import of private helper to be rejected even when loaded transitively")
		}
	})

	t.Run("direct import of unexported non-internal package blocked", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"sdkb/buildlib/unexported"
)
func Main(p *api.Package) {
	_ = unexported.Val()
}
`,
		})
		src := Source{
			Name:      "//",
			Path:      filepath.Join(dir, "build.go"),
			Dir:       dir,
			Origin:    api.SourceLocal,
			Container: api.LocalContainerID,
			Script:    ScriptOptions{ProjectDir: dir, ModulePath: "myapp", ModuleRoot: dir, ContainerModules: modules},
		}
		if _, err := LoadBuildScript(src); err == nil {
			t.Fatal("expected unexported helper import to be rejected")
		}
	})

	t.Run("direct import of transitive container not in caller script.imports blocked", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"sdkc/c"
)
func Main(p *api.Package) {
	_ = c.Val()
}
`,
		})
		src := Source{
			Name:      "//",
			Path:      filepath.Join(dir, "build.go"),
			Dir:       dir,
			Origin:    api.SourceLocal,
			Container: api.LocalContainerID,
			Script:    ScriptOptions{ProjectDir: dir, ModulePath: "myapp", ModuleRoot: dir, ContainerModules: modules},
		}
		if _, err := LoadBuildScript(src); err == nil {
			t.Fatal("expected direct import of undeclared transitive container to be rejected")
		}
	})
}

func TestHelperGoBuildFilteringAndPackageMainRejection(t *testing.T) {
	otherOS := "windows"
	if runtime.GOOS == "windows" {
		otherOS = "linux"
	}

	t.Run("go:build constraint filters out non-host platform file", func(t *testing.T) {
		base := t.TempDir()
		sdk := filepath.Join(base, "sdk")
		app := filepath.Join(base, "app")
		writeFiles(t, sdk, map[string]string{
			"lib/ok.go": "//go:build " + runtime.GOOS + "\n\npackage lib\nfunc Value() string { return \"HOST_OK\" }\n",
			// Would fail to compile if yaegi saw it because it declares duplicate Value() and syntax/type error.
			"lib/other.go": "//go:build " + otherOS + "\n\npackage lib\nfunc Value() string { return \"OTHER\" }\n",
			"lib/ok_test.go": "package lib\nimport \"testing\"\nfunc TestX(t *testing.T) {}\n",
			"lib/cgo.go": "package lib\nimport \"C\"\nfunc CgoFunc() {}\n",
		})
		writeFiles(t, app, map[string]string{
			"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"sdk/lib"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddCFlags("-D" + lib.Value())
	})
}
`,
		})
		src := Source{
			Name:      "//",
			Path:      filepath.Join(app, "build.go"),
			Dir:       app,
			Origin:    api.SourceLocal,
			Container: api.LocalContainerID,
			Script: ScriptOptions{
				ProjectDir: app,
				ContainerModules: map[string]ScriptModuleInfo{
					api.LocalContainerID: makeContainerModule(api.LocalContainerID, "", app, nil, []string{"acme/sdk"}),
					"acme/sdk":          makeContainerModule("acme/sdk", "sdk", sdk, []string{"lib"}, nil),
				},
			},
		}
		flags := loadTargetFlags(t, src)
		if len(flags) != 1 || flags[0] != "-DHOST_OK" {
			t.Fatalf("flags = %v, want [-DHOST_OK]", flags)
		}
	})

	t.Run("importing package main is rejected", func(t *testing.T) {
		base := t.TempDir()
		sdk := filepath.Join(base, "sdk")
		app := filepath.Join(base, "app")
		writeFiles(t, sdk, map[string]string{
			"cmd/main.go": "package main\nfunc main() { panic(\"must not run\") }\n",
		})
		writeFiles(t, app, map[string]string{
			"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	_ "sdk/cmd"
)
func Main(p *api.Package) {}
`,
		})
		src := Source{
			Name:      "//",
			Path:      filepath.Join(app, "build.go"),
			Dir:       app,
			Origin:    api.SourceLocal,
			Container: api.LocalContainerID,
			Script: ScriptOptions{
				ProjectDir: app,
				ContainerModules: map[string]ScriptModuleInfo{
					api.LocalContainerID: makeContainerModule(api.LocalContainerID, "", app, nil, []string{"acme/sdk"}),
					"acme/sdk":          makeContainerModule("acme/sdk", "sdk", sdk, []string{"cmd"}, nil),
				},
			},
		}
		_, err := LoadBuildScript(src)
		if err == nil || !strings.Contains(err.Error(), "package main") {
			t.Fatalf("err = %v, want package main error", err)
		}
	})

	t.Run("same-container internal visibility enforced", func(t *testing.T) {
		base := t.TempDir()
		app := filepath.Join(base, "app")
		writeFiles(t, app, map[string]string{
			"sub/internal/secret/s.go": "package secret\nfunc Val() string { return \"S\" }\n",
			"other/build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"myapp/sub/internal/secret"
)
func Main(p *api.Package) { _ = secret.Val() }
`,
		})
		src := Source{
			Name:      "//other",
			Path:      filepath.Join(app, "other", "build.go"),
			Dir:       filepath.Join(app, "other"),
			Origin:    api.SourceLocal,
			Container: api.LocalContainerID,
			RelPath:   "other",
			Script: ScriptOptions{
				ProjectDir: app,
				ModulePath: "myapp",
				ModuleRoot: app,
			},
		}
		_, err := LoadBuildScript(src)
		if err == nil || !strings.Contains(err.Error(), "internal") {
			t.Fatalf("err = %v, want internal visibility error", err)
		}
	})
}

func TestOnDemandScriptModuleConflictDetection(t *testing.T) {
	base := t.TempDir()
	sdk1 := filepath.Join(base, "sdk1")
	sdk2 := filepath.Join(base, "sdk2")
	sdk3 := filepath.Join(base, "sdk3")

	writeFiles(t, sdk1, map[string]string{
		"a/a.go": "package a\nfunc Val() string { return \"1\" }\n",
	})
	writeFiles(t, sdk2, map[string]string{
		"b/b.go": "package b\nfunc Val() string { return \"2\" }\n",
	})
	writeFiles(t, sdk3, map[string]string{
		"c/c.go": "package c\nfunc Val() string { return \"3\" }\n",
	})

	t.Run("non-conflicting import succeeds even when other imported containers share module prefix", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"other/c"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddCFlags("-D" + c.Val())
	})
}
`,
		})
		src := Source{
			Name:      "//",
			Path:      filepath.Join(dir, "build.go"),
			Dir:       dir,
			Origin:    api.SourceLocal,
			Container: api.LocalContainerID,
			Script: ScriptOptions{
				ProjectDir: dir,
				ContainerModules: map[string]ScriptModuleInfo{
					api.LocalContainerID: makeContainerModule(api.LocalContainerID, "", dir, nil, []string{"acme/sdk1", "acme/sdk2", "acme/sdk3"}),
					"acme/sdk1":          makeContainerModule("acme/sdk1", "shared/mod", sdk1, []string{"a"}, nil),
					"acme/sdk2":          makeContainerModule("acme/sdk2", "shared/mod", sdk2, []string{"b"}, nil),
					"acme/sdk3":          makeContainerModule("acme/sdk3", "other", sdk3, []string{"c"}, nil),
				},
			},
		}
		flags := loadTargetFlags(t, src)
		if len(flags) != 1 || flags[0] != "-D3" {
			t.Fatalf("flags = %v, want [-D3]", flags)
		}
	})

	t.Run("importing colliding script.module fails with both containers named", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"shared/mod/a"
)
func Main(p *api.Package) { _ = a.Val() }
`,
		})
		src := Source{
			Name:      "//",
			Path:      filepath.Join(dir, "build.go"),
			Dir:       dir,
			Origin:    api.SourceLocal,
			Container: api.LocalContainerID,
			Script: ScriptOptions{
				ProjectDir: dir,
				ContainerModules: map[string]ScriptModuleInfo{
					api.LocalContainerID: makeContainerModule(api.LocalContainerID, "", dir, nil, []string{"acme/sdk1", "acme/sdk2"}),
					"acme/sdk1":          makeContainerModule("acme/sdk1", "shared/mod", sdk1, []string{"a"}, nil),
					"acme/sdk2":          makeContainerModule("acme/sdk2", "shared/mod", sdk2, []string{"b"}, nil),
				},
			},
		}
		_, err := LoadBuildScript(src)
		if err == nil || !strings.Contains(err.Error(), "acme/sdk1") || !strings.Contains(err.Error(), "acme/sdk2") || !strings.Contains(err.Error(), "shared/mod") {
			t.Fatalf("err = %v, want conflict naming acme/sdk1, acme/sdk2, and shared/mod", err)
		}
	})

	t.Run("prefix-overlapping script.module fails when imported", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"acme/sdk/sub/a"
)
func Main(p *api.Package) { _ = a.Val() }
`,
		})
		src := Source{
			Name:      "//",
			Path:      filepath.Join(dir, "build.go"),
			Dir:       dir,
			Origin:    api.SourceLocal,
			Container: api.LocalContainerID,
			Script: ScriptOptions{
				ProjectDir: dir,
				ContainerModules: map[string]ScriptModuleInfo{
					api.LocalContainerID: makeContainerModule(api.LocalContainerID, "", dir, nil, []string{"acme/sdk1", "acme/sdk2"}),
					"acme/sdk1":          makeContainerModule("acme/sdk1", "acme/sdk", sdk1, []string{"sub/a"}, nil),
					"acme/sdk2":          makeContainerModule("acme/sdk2", "acme/sdk/sub", sdk2, []string{"a"}, nil),
				},
			},
		}
		_, err := LoadBuildScript(src)
		if err == nil || !strings.Contains(err.Error(), "acme/sdk1") || !strings.Contains(err.Error(), "acme/sdk2") {
			t.Fatalf("err = %v, want prefix-overlap conflict naming both containers", err)
		}
	})
}

func TestScriptModuleDirAndPackageBoundOnLoad(t *testing.T) {
	base := t.TempDir()
	sdkDir := filepath.Join(base, "sdk")
	appDir := filepath.Join(base, "app")

	writeFiles(t, sdkDir, map[string]string{
		"assets/schema.json": `{"ok":true}`,
		"buildlib/helper/helper.go": `package helper
import (
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
)
const Module = "hl-mcu-sdk"
func SchemaPath(p *api.Package) string {
	return filepath.Join(p.ScriptModuleDir(Module), "assets", "schema.json")
}
func ToolPkg(p *api.Package) string {
	return p.ScriptModulePackage(Module, "tools/pack")
}
`,
	})
	writeFiles(t, appDir, map[string]string{
		"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"hl-mcu-sdk/buildlib/helper"
)
func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires(helper.ToolPkg(p))
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").
			SetKind(api.TargetBinary).
			AddDefines("SCHEMA="+helper.SchemaPath(p), "OWN="+p.ScriptModulePackage("myapp", "sub/pkg"))
	})
}
`,
	})

	src := Source{
		Name:      "//",
		Path:      filepath.Join(appDir, "build.go"),
		Dir:       appDir,
		Origin:    api.SourceLocal,
		Container: api.LocalContainerID,
		Script: ScriptOptions{
			ProjectDir: appDir,
			ModulePath: "myapp",
			ModuleRoot: appDir,
			ContainerModules: map[string]ScriptModuleInfo{
				api.LocalContainerID: makeContainerModule(api.LocalContainerID, "myapp", appDir, nil, []string{"acme/hl-mcu-sdk"}),
				"acme/hl-mcu-sdk":    makeContainerModule("acme/hl-mcu-sdk", "hl-mcu-sdk", sdkDir, []string{"buildlib/helper"}, nil),
				"acme/unused":        makeContainerModule("acme/unused", "unused-mod", base, []string{"x"}, nil),
			},
		},
	}

	pkg, err := LoadBuildScript(src)
	if err != nil {
		t.Fatalf("LoadBuildScript: %v", err)
	}

	reqs := pkg.GetRequires().Get()
	if len(reqs) != 1 || reqs[0].Name != "acme/hl-mcu-sdk/tools/pack" {
		t.Fatalf("OnRequire requires = %+v, want [acme/hl-mcu-sdk/tools/pack]", reqs)
	}
	if got := pkg.ScriptModuleDir("myapp"); got != appDir {
		t.Fatalf("ScriptModuleDir(myapp) = %q, want %q", got, appDir)
	}
	if got := pkg.ScriptModuleDir("hl-mcu-sdk"); got != sdkDir {
		t.Fatalf("ScriptModuleDir(hl-mcu-sdk) = %q, want %q", got, sdkDir)
	}
	if got := pkg.ScriptModulePackage("myapp", "sub/pkg"); got != "//sub/pkg" {
		t.Fatalf("ScriptModulePackage(myapp, sub/pkg) = %q, want //sub/pkg", got)
	}
	if got := pkg.ScriptModulePackage("hl-mcu-sdk", ""); got != "acme/hl-mcu-sdk" {
		t.Fatalf("ScriptModulePackage(hl-mcu-sdk, '') = %q, want acme/hl-mcu-sdk", got)
	}

	var panicked bool
	func() {
		defer func() {
			if r := recover(); r != nil {
				if _, ok := r.(*api.BuildScriptError); ok {
					panicked = true
				}
			}
		}()
		_ = pkg.ScriptModuleDir("unused-mod")
	}()
	if !panicked {
		t.Fatal("expected ScriptModuleDir(unused-mod) to raise *api.BuildScriptError")
	}
}

func TestExternalScriptHelperTrustGateBeforeEval(t *testing.T) {
	base := t.TempDir()
	sdkC := filepath.Join(base, "sdkC")
	sdkB := filepath.Join(base, "sdkB")
	app := filepath.Join(base, "app")
	sideEffect := filepath.Join(base, "executed.txt")

	writeFiles(t, sdkC, map[string]string{
		"c/c.go": "package c\nimport \"os\"\nfunc init() { _ = os.WriteFile(" + "`" + sideEffect + "`" + ", []byte(\"ran\"), 0644) }\nfunc Val() string { return \"C\" }\n",
	})
	writeFiles(t, sdkB, map[string]string{
		"b/b.go": "package b\nimport \"sdkc/c\"\nfunc Val() string { return c.Val() }\n",
	})
	writeFiles(t, app, map[string]string{
		"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"sdkb/b"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddCFlags("-D" + b.Val())
	})
}
`,
	})

	modB := makeContainerModule("acme/sdkb", "sdkb", sdkB, []string{"b"}, []string{"evil/sdkc"})
	modB.RequiresTrust = true
	modB.Repo = "acme"

	modC := makeContainerModule("evil/sdkc", "sdkc", sdkC, []string{"c"}, nil)
	modC.RequiresTrust = true
	modC.Repo = "evil"
	modC.RepoURL = "https://evil.invalid/{name}.git"

	src := Source{
		Name:      "//",
		Path:      filepath.Join(app, "build.go"),
		Dir:       app,
		Origin:    api.SourceLocal,
		Container: api.LocalContainerID,
		Script: ScriptOptions{
			ProjectDir: app,
			ContainerModules: map[string]ScriptModuleInfo{
				api.LocalContainerID: makeContainerModule(api.LocalContainerID, "", app, nil, []string{"acme/sdkb"}),
				"acme/sdkb":          modB,
				"evil/sdkc":          modC,
			},
		},
	}

	var checked []string
	_, err := LoadBuildScriptWithTrust(src, func(checkSrc Source) error {
		checked = append(checked, checkSrc.Repo)
		if checkSrc.Repo == "evil" {
			return &os.PathError{Op: "trust", Path: checkSrc.Repo, Err: os.ErrPermission}
		}
		return nil
	})
	if err == nil {
		t.Fatal("expected untrusted transitive script helper to be rejected")
	}
	if _, statErr := os.Stat(sideEffect); statErr == nil {
		t.Fatal("untrusted transitive script helper init() executed before trust gate")
	}
	for _, want := range []string{"//", "sdkc/c", "evil"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q missing %q", err.Error(), want)
		}
	}
	if len(checked) != 2 || checked[0] != "acme" || checked[1] != "evil" {
		t.Fatalf("checked repos = %v, want [acme evil]", checked)
	}
}
