package pipeline

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
)

func TestNewConfigPreviewerEvaluatesDraftWithoutMutatingEagerGraph(t *testing.T) {
	s := sessionFixture(t)
	app := s.ctx.DepGraph.Packages["//app"]
	dep := s.ctx.DepGraph.Packages["//dep"]
	usbPkg := localNode("//usb-stack")
	usbPkg.Source.Dir = t.TempDir()
	s.ctx.DepGraph.Packages["//usb-stack"] = usbPkg
	s.ctx.DepGraph.Roots = []string{"//app"}

	app.Pkg.AddRequires("//dep")
	app.Pkg.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("usb").SetDefault(false)
		ctx.Option("diag").SetDefault(true)
	})
	app.Pkg.OnRequire(func(ctx *api.RequireContext) {
		if ctx.When("usb", true) {
			ctx.AddRequires("//usb-stack")
		}
	})
	app.Pkg.OnConfigureDeps(func(ctx *api.DepConfigContext) {
		ctx.SetDefault("//dep", "shell", ctx.Bool("diag"))
		if ctx.Bool("usb") {
			ctx.SetDefault("//usb-stack", "cdc", true)
		}
	})
	dep.Pkg.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("shell").SetDefault(false)
	})
	usbPkg.Pkg.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("cdc").SetDefault(false)
	})

	app.Deps = []string{"//dep", "//usb-stack"}
	if err := s.ctx.Resolver.UpdateOrder(); err != nil {
		t.Fatal(err)
	}
	if err := runConfigPhase(s.ctx); err != nil {
		t.Fatal(err)
	}

	s.ctx.ConfigPath = filepath.Join(s.ctx.WorkDir, "configs", "wifi-ble.json")
	if wb := NewConfigWorkbench(s.ctx); wb == nil || wb.ConfigFile != "configs/wifi-ble.json" {
		t.Fatalf("NewConfigWorkbench ConfigFile = %v, want configs/wifi-ble.json", wb)
	}

	preview := NewConfigPreviewer(s.ctx)
	s.ctx.Resolver.Close()
	s.ctx.Resolver = nil

	p0, ok := preview(s.ctx.Config)
	if !ok {
		t.Fatal("initial preview failed")
	}
	if !p0.ActivePackages["//app"] || !p0.ActivePackages["//dep"] || p0.ActivePackages["//usb-stack"] {
		t.Fatalf("unexpected initial active packages: %v", p0.ActivePackages)
	}
	if p0.DerivedOptions["//dep"]["shell"] != true || p0.DerivedOwners["//dep"]["shell"] != "//app" {
		t.Fatalf("expected //dep:shell=true derived by //app, got val=%v owner=%q", p0.DerivedOptions["//dep"]["shell"], p0.DerivedOwners["//dep"]["shell"])
	}

	draft := s.ctx.Config.Clone()
	config.SetEntry(draft, "//app", &config.EntryConfig{
		Options: map[string]any{"usb": true},
	})
	p1, ok := preview(draft)
	if !ok {
		t.Fatal("draft preview failed")
	}
	if !p1.ActivePackages["//usb-stack"] {
		t.Fatalf("expected //usb-stack active when usb=true: %v", p1.ActivePackages)
	}
	if p1.DerivedOptions["//usb-stack"]["cdc"] != true || p1.DerivedOwners["//usb-stack"]["cdc"] != "//app" {
		t.Fatalf("expected //usb-stack:cdc=true derived by //app, got val=%v owner=%q", p1.DerivedOptions["//usb-stack"]["cdc"], p1.DerivedOwners["//usb-stack"]["cdc"])
	}

	if s.ctx.DepGraph.IsFrozen() {
		t.Fatal("preview must not freeze DepGraph")
	}
	if !containsString(app.Deps, "//usb-stack") {
		t.Fatalf("eager app.Deps was mutated: %v", app.Deps)
	}
}

func TestNewConfigWorkbenchMultiUnitExtendsPreviewAndConsumers(t *testing.T) {
	s := sessionFixture(t)
	root := s.ctx.Paths.ProjectDir
	s.ctx.WorkDir = root

	addLocal := func(name string) *resolver.PackageNode {
		rel := name[2:]
		dir := filepath.Join(root, rel)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "build.go"), []byte("package main\n"), 0644); err != nil {
			t.Fatal(err)
		}
		node := localNode(name)
		node.RelPath = rel
		node.Source.Dir = dir
		node.Source.Path = filepath.Join(dir, "build.go")
		s.ctx.DepGraph.Packages[name] = node
		return node
	}

	app := s.ctx.DepGraph.Packages["//app"]
	boardEvb := addLocal("//board/evb")
	boardK137 := addLocal("//board/k137")
	demoLvgl := addLocal("//demos/lvgl")
	boot := addLocal("//boot")
	firmware := addLocal("//firmware")
	orphan := addLocal("//orphan")

	app.Pkg.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("board").SetType(api.OptionChoice).SetValues("evb", "k137").SetDefault("evb")
		ctx.Option("demo").SetDefault(false)
	})
	app.Pkg.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires(ctx.Select("board", map[string]string{
			"evb":  "//board/evb",
			"k137": "//board/k137",
		}))
		if ctx.When("demo", true) {
			ctx.AddRequires("//demos/lvgl")
		}
	})
	app.Pkg.OnConfigureDeps(func(ctx *api.DepConfigContext) {
		if ctx.Bool("demo") {
			ctx.SetDefault("//demos/lvgl", "fps", 60)
		}
	})
	app.Pkg.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid).AddOutputs(ctx.BuildPath("app.out"))
	})
	demoLvgl.Pkg.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("fps").SetDefault(30)
	})
	boardEvb.Pkg.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("rev").SetDefault("a")
	})
	boardK137.Pkg.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("rev").SetDefault("b")
	})
	boot.Pkg.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("board").SetType(api.OptionChoice).SetValues("evb", "k137").SetDefault("evb")
	})
	boot.Pkg.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires(ctx.Select("board", map[string]string{
			"evb":  "//board/evb",
			"k137": "//board/k137",
		}))
	})
	boot.Pkg.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("boot").SetKind(api.TargetVoid).AddOutputs(ctx.BuildPath("boot.out"))
	})
	firmware.Pkg.OnBuild(func(ctx *api.BuildContext) {
		t := ctx.Target("bundle").SetKind(api.TargetVoid)
		t.UseTargetOutput("@app://app:app")
		t.UseTargetOutput("@boot://boot:boot")
	})
	orphan.Pkg.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("orphan").SetKind(api.TargetVoid)
	})

	app.Deps = []string{"//board/evb", "//board/k137", "//demos/lvgl"}
	boot.Deps = []string{"//board/evb", "//board/k137"}
	if err := s.ctx.Resolver.UpdateOrder(); err != nil {
		t.Fatal(err)
	}

	skuPath := filepath.Join(root, "configs", "sku-k137.json")
	prodPath := filepath.Join(root, "configs", "product.json")
	if err := os.MkdirAll(filepath.Dir(skuPath), 0755); err != nil {
		t.Fatal(err)
	}
	skuJSON := `{
  "version": "1",
  "root": "//app",
  "entries": {
    "//app": { "options": { "board": "k137", "demo": true } }
  }
}`
	prodJSON := `{
  "version": "1",
  "units": {
    "boot":     { "root": "//boot", "install": false, "entries": { "//boot": { "options": { "board": "k137" } } } },
    "app":      { "extends": "sku-k137", "install": false },
    "firmware": { "root": "//firmware", "install": true },
    "orphan":   { "root": "//orphan", "install": false }
  }
}`
	if err := os.WriteFile(skuPath, []byte(skuJSON), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prodPath, []byte(prodJSON), 0644); err != nil {
		t.Fatal(err)
	}

	leaf, err := config.Load(prodPath)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := config.ResolveProjectConfig(root, prodPath, leaf)
	if err != nil {
		t.Fatal(err)
	}
	s.ctx.Config = leaf
	s.ctx.ConfigPath = prodPath
	s.ctx.ResolvedConfig = resolved
	if err := Configure(s.ctx); err != nil {
		t.Fatal(err)
	}

	wb := NewConfigWorkbench(s.ctx)
	if wb == nil || !wb.MultiUnit {
		t.Fatalf("expected multi-unit workbench, got %+v", wb)
	}
	byName := make(map[string]*config.WorkbenchUnit, len(wb.Units))
	for _, u := range wb.Units {
		byName[u.Name] = u
	}

	appUnit := byName["app"]
	if appUnit == nil || appUnit.Workbench == nil {
		t.Fatalf("missing app unit workbench")
	}
	initPrev := appUnit.Workbench.InitialPreview
	if !initPrev.ActivePackages["//board/k137"] || initPrev.ActivePackages["//board/evb"] {
		t.Fatalf("app initial preview boards = %v, want //board/k137 active and //board/evb inactive", initPrev.ActivePackages)
	}
	if !initPrev.ActivePackages["//demos/lvgl"] {
		t.Fatalf("app initial preview missing inherited //demos/lvgl: %v", initPrev.ActivePackages)
	}
	if initPrev.DerivedOptions["//demos/lvgl"]["fps"] != 60 {
		t.Fatalf("app initial derived //demos/lvgl:fps = %v, want 60", initPrev.DerivedOptions["//demos/lvgl"]["fps"])
	}

	draft := appUnit.Workbench.BaseConfig.Clone()
	config.SetEntry(draft, "//app", &config.EntryConfig{
		Options: map[string]any{"board": "evb", "demo": false},
	})
	updatedPrev, ok := appUnit.Workbench.Preview(draft)
	if !ok {
		t.Fatal("app preview failed")
	}
	if !updatedPrev.ActivePackages["//board/evb"] || updatedPrev.ActivePackages["//board/k137"] || updatedPrev.ActivePackages["//demos/lvgl"] {
		t.Fatalf("app updated preview = %v, want //board/evb active only", updatedPrev.ActivePackages)
	}

	bootUnit := byName["boot"]
	if bootUnit == nil || !bootUnit.Workbench.InitialPreview.ActivePackages["//board/k137"] {
		t.Fatalf("boot preview polluted or missing //board/k137: %+v", bootUnit)
	}

	if !slices.Equal(appUnit.Consumers, []string{"firmware"}) {
		t.Fatalf("app Consumers = %v, want [firmware]", appUnit.Consumers)
	}
	if !slices.Equal(bootUnit.Consumers, []string{"firmware"}) {
		t.Fatalf("boot Consumers = %v, want [firmware]", bootUnit.Consumers)
	}
	if orphanUnit := byName["orphan"]; orphanUnit == nil || len(orphanUnit.Consumers) != 0 {
		t.Fatalf("orphan Consumers = %v, want empty", orphanUnit)
	}
	if fwUnit := byName["firmware"]; fwUnit == nil || len(fwUnit.Consumers) != 0 {
		t.Fatalf("firmware Consumers = %v, want empty", fwUnit)
	}
}

func TestNewConfigWorkbenchMultiUnitBoardChipPreviewAndDoctorToolchains(t *testing.T) {
	s := sessionFixture(t)
	root := s.ctx.Paths.ProjectDir
	s.ctx.WorkDir = root

	addLocal := func(name string) *resolver.PackageNode {
		rel := name[2:]
		dir := filepath.Join(root, rel)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "build.go"), []byte("package main\n"), 0644); err != nil {
			t.Fatal(err)
		}
		node := localNode(name)
		node.RelPath = rel
		node.Source.Dir = dir
		node.Source.Path = filepath.Join(dir, "build.go")
		s.ctx.DepGraph.Packages[name] = node
		return node
	}

	app := s.ctx.DepGraph.Packages["//app"]
	boot := addLocal("//boot")
	_ = addLocal("//firmware")
	boardF539 := addLocal("//board/f539")
	boardRV := addLocal("//board/rv")
	boardConflict := addLocal("//board/conflict")
	chipF539 := addLocal("//chip/py32f539")
	chipRV := addLocal("//chip/rv32")

	chipF539.Pkg.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetChipProfile(api.ChipProfile{
			Name:               "py32f539",
			PreferredToolchain: "arm-none-eabi",
			TargetOS:           "none",
			TargetTriple:       "arm-none-eabi",
		})
	})
	chipRV.Pkg.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetChipProfile(api.ChipProfile{
			Name:               "rv32",
			PreferredToolchain: "riscv-gcc",
			TargetOS:           "none",
			TargetTriple:       "riscv32-unknown-elf",
		})
	})
	boardF539.Pkg.AddRequires("//chip/py32f539")
	boardF539.Deps = []string{"//chip/py32f539"}
	boardRV.Pkg.AddRequires("//chip/rv32")
	boardRV.Deps = []string{"//chip/rv32"}
	boardConflict.Pkg.AddRequires("//chip/py32f539", "//chip/rv32")
	boardConflict.Deps = []string{"//chip/py32f539", "//chip/rv32"}

	app.Pkg.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("board").SetType(api.OptionChoice).SetValues("f539", "rv", "conflict").SetDefault("f539")
	})
	app.Pkg.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires(ctx.Select("board", map[string]string{
			"f539":     "//board/f539",
			"rv":       "//board/rv",
			"conflict": "//board/conflict",
		}))
	})
	boot.Pkg.AddRequires("//board/f539")

	app.Deps = []string{"//board/f539", "//board/rv", "//board/conflict"}
	boot.Deps = []string{"//board/f539"}
	if err := s.ctx.Resolver.UpdateOrder(); err != nil {
		t.Fatal(err)
	}

	cfgDir := filepath.Join(root, "configs")
	if err := os.MkdirAll(cfgDir, 0755); err != nil {
		t.Fatal(err)
	}
	prodPath := filepath.Join(cfgDir, "prod.json")
	prodJSON := `{
  "version": "1",
  "units": {
    "app": { "root": "//app" },
    "boot": { "root": "//boot" },
    "firmware": { "root": "//firmware" }
  }
}`
	if err := os.WriteFile(prodPath, []byte(prodJSON), 0644); err != nil {
		t.Fatal(err)
	}
	leaf, err := config.Load(prodPath)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := config.ResolveProjectConfig(root, prodPath, leaf)
	if err != nil {
		t.Fatal(err)
	}
	s.ctx.Config = leaf
	s.ctx.ConfigPath = prodPath
	s.ctx.ResolvedConfig = resolved
	if err := Configure(s.ctx); err != nil {
		t.Fatal(err)
	}

	wb := NewConfigWorkbench(s.ctx)
	if wb == nil || !wb.MultiUnit {
		t.Fatalf("expected multi-unit workbench, got %+v", wb)
	}
	byName := make(map[string]*config.WorkbenchUnit, len(wb.Units))
	for _, u := range wb.Units {
		byName[u.Name] = u
	}

	appWb := byName["app"].Workbench
	if appWb.CurrentToolchain != "arm-none-eabi" {
		t.Fatalf("app CurrentToolchain = %q, want arm-none-eabi", appWb.CurrentToolchain)
	}
	if !appWb.InitialPreview.ActiveChip.Known || appWb.InitialPreview.ActiveChip.Profile.Name != "py32f539" || appWb.InitialPreview.ActiveChip.Owner != "//chip/py32f539" || appWb.InitialPreview.ActiveChip.Conflict != "" {
		t.Fatalf("app InitialPreview.ActiveChip = %+v", appWb.InitialPreview.ActiveChip)
	}

	fwWb := byName["firmware"].Workbench
	if fwWb.CurrentToolchain != "host" {
		t.Fatalf("firmware CurrentToolchain = %q, want host", fwWb.CurrentToolchain)
	}
	if !fwWb.InitialPreview.ActiveChip.Known || fwWb.InitialPreview.ActiveChip.Profile.Name != "" || fwWb.InitialPreview.ActiveChip.Conflict != "" {
		t.Fatalf("firmware InitialPreview.ActiveChip = %+v, want known empty", fwWb.InitialPreview.ActiveChip)
	}

	rvDraft := appWb.BaseConfig.Clone()
	config.SetEntry(rvDraft, "//app", &config.EntryConfig{Options: map[string]any{"board": "rv"}})
	rvPrev, ok := appWb.Preview(rvDraft)
	if !ok {
		t.Fatal("rv preview failed")
	}
	if !rvPrev.ActiveChip.Known || rvPrev.ActiveChip.Profile.Name != "rv32" || rvPrev.ActiveChip.Profile.PreferredToolchain != "riscv-gcc" || rvPrev.ActiveChip.Owner != "//chip/rv32" {
		t.Fatalf("rv ActiveChip = %+v", rvPrev.ActiveChip)
	}

	conflictDraft := appWb.BaseConfig.Clone()
	config.SetEntry(conflictDraft, "//app", &config.EntryConfig{Options: map[string]any{"board": "conflict"}})
	conflictPrev, ok := appWb.Preview(conflictDraft)
	if !ok {
		t.Fatal("conflict preview failed")
	}
	if !conflictPrev.ActiveChip.Known || conflictPrev.ActiveChip.Conflict == "" || conflictPrev.ActiveChip.Profile.Name != "" {
		t.Fatalf("conflict ActiveChip = %+v, want conflict with empty profile", conflictPrev.ActiveChip)
	}

	targets := ResolveDoctorToolchains(s.ctx)
	if len(targets) != 2 {
		t.Fatalf("ResolveDoctorToolchains = %+v, want 2 targets", targets)
	}
	if targets[0].Name != "arm-none-eabi" || !slices.Equal(targets[0].Units, []string{"app", "boot"}) || targets[0].Conflict != "" {
		t.Fatalf("targets[0] = %+v", targets[0])
	}
	if targets[1].Name != "host" || !slices.Equal(targets[1].Units, []string{"firmware"}) || targets[1].Conflict != "" {
		t.Fatalf("targets[1] = %+v", targets[1])
	}
}
