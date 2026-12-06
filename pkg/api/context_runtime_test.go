package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/toolchain"
)

func newTestRuntimeFixture(t *testing.T) (*Package, BindRuntimeConfig, string, string, string, string) {
	t.Helper()
	tmp := t.TempDir()
	recipeDir := filepath.Join(tmp, "recipe")
	srcDir := filepath.Join(tmp, "upstream")
	buildDir := filepath.Join(tmp, "build")
	installDir := filepath.Join(tmp, "install")
	for _, d := range []string{recipeDir, srcDir, buildDir, installDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	tc := &toolchain.Toolchain{
		Name:   "arm-none-eabi",
		Prefix: "arm-none-eabi-",
		Tools: toolchain.Tools{
			CC:      "arm-none-eabi-gcc",
			CXX:     "arm-none-eabi-g++",
			AR:      "arm-none-eabi-ar",
			OBJCOPY: "arm-none-eabi-objcopy",
			SIZE:    "arm-none-eabi-size",
			OBJDUMP: "arm-none-eabi-objdump",
			NM:      "arm-none-eabi-nm",
		},
	}

	pkg := NewPackage().
		SetName("demo").
		SetScriptDir(recipeDir)
	BindScriptModules(pkg, map[string]BindScriptModule{
		"example.com/sdk": {ContainerID: "official/sdk", Dir: filepath.Join(tmp, "sdk")},
	})
	cfg := BindRuntimeConfig{
		Dirs:        PkgDirs{SourceDir: recipeDir, BuildDir: buildDir, InstallDir: installDir},
		SrcCodeDir:  srcDir,
		Toolchain:   tc,
		Platform:    Platform{OS: "none", Triple: "arm-none-eabi"},
		GlobalFlags: [4][]string{{"-DG_C"}, {"-DG_CXX"}, {"-Wl,--gc-sections"}, {"m"}},
	}
	return pkg, cfg, recipeDir, srcDir, buildDir, installDir
}

func TestPackageAndConfigContextRecipeDir(t *testing.T) {
	pkg, _, recipeDir, _, _, _ := newTestRuntimeFixture(t)

	if got := pkg.RecipeDir(); got != recipeDir {
		t.Fatalf("pkg.RecipeDir() = %q, want %q", got, recipeDir)
	}

	cfgCtx := NewConfigContextWithPackage("demo", pkg)
	if got := cfgCtx.RecipeDir(); got != recipeDir {
		t.Fatalf("cfgCtx.RecipeDir() = %q, want %q", got, recipeDir)
	}
	if got := cfgCtx.ScriptModulePackage("example.com/sdk", "chip/py32"); got != "official/sdk/chip/py32" {
		t.Fatalf("cfgCtx.ScriptModulePackage() = %q, want %q", got, "official/sdk/chip/py32")
	}
	if got := cfgCtx.ScriptModuleDir("example.com/sdk"); !strings.HasSuffix(got, "sdk") {
		t.Fatalf("cfgCtx.ScriptModuleDir() = %q, want suffix sdk", got)
	}
}

func TestBuildContextRuntimePathsToolchainAndHelpers(t *testing.T) {
	pkg, cfg, recipeDir, srcDir, buildDir, installDir := newTestRuntimeFixture(t)
	ctx := BindSetPackage(NewBuildContext("demo", nil), pkg)
	BindBuildContextRuntime(ctx, cfg)

	if got := ctx.RecipeDir(); got != recipeDir {
		t.Errorf("RecipeDir() = %q, want %q", got, recipeDir)
	}
	if got := ctx.SourceDir(); got != srcDir {
		t.Errorf("SourceDir() = %q, want %q", got, srcDir)
	}
	if got := ctx.BuildDir(); got != buildDir {
		t.Errorf("BuildDir() = %q, want %q", got, buildDir)
	}
	if got := ctx.InstallDir(); got != installDir {
		t.Errorf("InstallDir() = %q, want %q", got, installDir)
	}
	if got := ctx.BuildPath("sub", "out.h"); got != filepath.Join(buildDir, "sub", "out.h") {
		t.Errorf("BuildPath() = %q, want %q", got, filepath.Join(buildDir, "sub", "out.h"))
	}
	if got := ctx.Toolchain(); got != cfg.Toolchain {
		t.Errorf("Toolchain() = %v, want %v", got, cfg.Toolchain)
	}
	if got := ctx.TargetOS(); got != "none" {
		t.Errorf("TargetOS() = %q, want %q", got, "none")
	}
	if got := ctx.TargetTriple(); got != "arm-none-eabi" {
		t.Errorf("TargetTriple() = %q, want %q", got, "arm-none-eabi")
	}
	if got := ctx.CC(); got != "arm-none-eabi-gcc" {
		t.Errorf("CC() = %q, want arm-none-eabi-gcc", got)
	}
	if got := ctx.CXX(); got != "arm-none-eabi-g++" {
		t.Errorf("CXX() = %q, want arm-none-eabi-g++", got)
	}
	if got := ctx.AR(); got != "arm-none-eabi-ar" {
		t.Errorf("AR() = %q, want arm-none-eabi-ar", got)
	}
	if got := ctx.Prefix(); got != "arm-none-eabi-" {
		t.Errorf("Prefix() = %q, want arm-none-eabi-", got)
	}
	if got := ctx.ObjCopy(); got != "arm-none-eabi-objcopy" {
		t.Errorf("ObjCopy() = %q, want arm-none-eabi-objcopy", got)
	}
	if got := ctx.Size(); got != "arm-none-eabi-size" {
		t.Errorf("Size() = %q, want arm-none-eabi-size", got)
	}
	if got := ctx.ObjDump(); got != "arm-none-eabi-objdump" {
		t.Errorf("ObjDump() = %q, want arm-none-eabi-objdump", got)
	}
	if got := ctx.NM(); got != "arm-none-eabi-nm" {
		t.Errorf("NM() = %q, want arm-none-eabi-nm", got)
	}
	if got := ctx.GlobalCFlags(); len(got) != 1 || got[0] != "-DG_C" {
		t.Errorf("GlobalCFlags() = %v, want [-DG_C]", got)
	}
	if got := ctx.GlobalCxxFlags(); len(got) != 1 || got[0] != "-DG_CXX" {
		t.Errorf("GlobalCxxFlags() = %v, want [-DG_CXX]", got)
	}
	if got := ctx.GlobalLdFlags(); len(got) != 1 || got[0] != "-Wl,--gc-sections" {
		t.Errorf("GlobalLdFlags() = %v, want [-Wl,--gc-sections]", got)
	}
	if got := ctx.GlobalLinks(); len(got) != 1 || got[0] != "m" {
		t.Errorf("GlobalLinks() = %v, want [m]", got)
	}
	if got := ctx.MergedCFlags("-DEXTRA"); !strings.Contains(got, "-DG_C") || !strings.Contains(got, "-DEXTRA") {
		t.Errorf("MergedCFlags() = %q, want -DG_C and -DEXTRA", got)
	}
	if got := ctx.MergedCxxFlags("-DEXTRA_CXX"); !strings.Contains(got, "-DG_CXX") || !strings.Contains(got, "-DEXTRA_CXX") {
		t.Errorf("MergedCxxFlags() = %q, want -DG_CXX and -DEXTRA_CXX", got)
	}
	if got := ctx.MergedLdFlags("-L/tmp"); !strings.Contains(got, "-Wl,--gc-sections") || !strings.Contains(got, "-L/tmp") {
		t.Errorf("MergedLdFlags() = %q, want -Wl,--gc-sections and -L/tmp", got)
	}
	if got := ctx.ScriptModulePackage("example.com/sdk", "system/ota"); got != "official/sdk/system/ota" {
		t.Errorf("ScriptModulePackage() = %q, want official/sdk/system/ota", got)
	}
	if got := ctx.ScriptModuleDir("example.com/sdk"); !strings.HasSuffix(got, "sdk") {
		t.Errorf("ScriptModuleDir() = %q, want suffix sdk", got)
	}

	// CMake directory & build type helpers delegate to pkg cleanly.
	ctx.SetCMakeBuildDir("cmbuild").SetCMakeInstallDir("cminstall").SetCMakeBuildType("MinSizeRel")
	if got := ctx.CMakeBuildDir(); got != filepath.Join(buildDir, "cmbuild") {
		t.Errorf("CMakeBuildDir() = %q, want %q", got, filepath.Join(buildDir, "cmbuild"))
	}
	if got := ctx.CMakeInstallDir(); got != filepath.Join(buildDir, "cminstall") {
		t.Errorf("CMakeInstallDir() = %q, want %q", got, filepath.Join(buildDir, "cminstall"))
	}
	if args := ctx.CMakeGlobalFlagsArgs(); len(args) == 0 {
		t.Errorf("CMakeGlobalFlagsArgs() expected non-empty args")
	}

	// DryRun getter reflects SetDryRun.
	if ctx.DryRun() {
		t.Errorf("DryRun() = true initially, want false")
	}
	ctx.SetDryRun(true)
	if !ctx.DryRun() {
		t.Errorf("DryRun() = false after SetDryRun(true), want true")
	}

	// SourceDir falls back to RecipeDir when SrcDir is not set.
	inPlacePkg := NewPackage().SetName("inplace").SetScriptDir(recipeDir)
	inPlaceCtx := BindSetPackage(NewBuildContext("inplace", nil), inPlacePkg)
	BindBuildContextRuntime(inPlaceCtx, BindRuntimeConfig{Dirs: PkgDirs{SourceDir: recipeDir}})
	if got := inPlaceCtx.SourceDir(); got != recipeDir {
		t.Errorf("in-place SourceDir() = %q, want %q", got, recipeDir)
	}
}

func TestInstallContextRuntimeMethods(t *testing.T) {
	pkg, cfg, recipeDir, srcDir, buildDir, installDir := newTestRuntimeFixture(t)
	ctx := BindSetInstallPackage(NewInstallContext("demo", nil), pkg)
	BindInstallContextRuntime(ctx, cfg)

	if got := ctx.RecipeDir(); got != recipeDir {
		t.Errorf("RecipeDir() = %q, want %q", got, recipeDir)
	}
	if got := ctx.SourceDir(); got != srcDir {
		t.Errorf("SourceDir() = %q, want %q", got, srcDir)
	}
	if got := ctx.BuildDir(); got != buildDir {
		t.Errorf("BuildDir() = %q, want %q", got, buildDir)
	}
	if got := ctx.InstallDir(); got != installDir {
		t.Errorf("InstallDir() = %q, want %q", got, installDir)
	}
	if got := ctx.Toolchain(); got != cfg.Toolchain {
		t.Errorf("Toolchain() = %v, want %v", got, cfg.Toolchain)
	}
	if got := ctx.TargetOS(); got != "none" {
		t.Errorf("TargetOS() = %q, want none", got)
	}
	if got := ctx.TargetTriple(); got != "arm-none-eabi" {
		t.Errorf("TargetTriple() = %q, want arm-none-eabi", got)
	}
	if got := ctx.ScriptModulePackage("example.com/sdk", "system/ota"); got != "official/sdk/system/ota" {
		t.Errorf("ScriptModulePackage() = %q, want official/sdk/system/ota", got)
	}
	if got := ctx.ScriptModuleDir("example.com/sdk"); !strings.HasSuffix(got, "sdk") {
		t.Errorf("ScriptModuleDir() = %q, want suffix sdk", got)
	}
}

func TestCleanContextRuntimeMethods(t *testing.T) {
	pkg, cfg, recipeDir, srcDir, buildDir, installDir := newTestRuntimeFixture(t)
	ctx := BindSetCleanPackage(NewCleanContext("demo", nil), pkg)
	BindCleanContextRuntime(ctx, cfg)

	if got := ctx.RecipeDir(); got != recipeDir {
		t.Errorf("RecipeDir() = %q, want %q", got, recipeDir)
	}
	if got := ctx.SourceDir(); got != srcDir {
		t.Errorf("SourceDir() = %q, want %q", got, srcDir)
	}
	if got := ctx.BuildDir(); got != buildDir {
		t.Errorf("BuildDir() = %q, want %q", got, buildDir)
	}
	if got := ctx.InstallDir(); got != installDir {
		t.Errorf("InstallDir() = %q, want %q", got, installDir)
	}
	if got := ctx.Toolchain(); got != cfg.Toolchain {
		t.Errorf("Toolchain() = %v, want %v", got, cfg.Toolchain)
	}
	if got := ctx.TargetOS(); got != "none" {
		t.Errorf("TargetOS() = %q, want none", got)
	}
	if got := ctx.TargetTriple(); got != "arm-none-eabi" {
		t.Errorf("TargetTriple() = %q, want arm-none-eabi", got)
	}
	if got := ctx.ScriptModulePackage("example.com/sdk", "system/ota"); got != "official/sdk/system/ota" {
		t.Errorf("ScriptModulePackage() = %q, want official/sdk/system/ota", got)
	}
	if got := ctx.ScriptModuleDir("example.com/sdk"); !strings.HasSuffix(got, "sdk") {
		t.Errorf("ScriptModuleDir() = %q, want suffix sdk", got)
	}
}

func TestDepConfigContextRuntimeMethods(t *testing.T) {
	pkg, cfg, recipeDir, srcDir, _, _ := newTestRuntimeFixture(t)
	ctx := BindSetDepConfigPackage(NewDepConfigContext("demo", recipeDir, nil, nil), pkg)
	BindDepConfigContextRuntime(ctx, cfg)

	if got := ctx.RecipeDir(); got != recipeDir {
		t.Errorf("RecipeDir() = %q, want %q", got, recipeDir)
	}
	if got := ctx.SourceDir(); got != srcDir {
		t.Errorf("SourceDir() = %q, want %q", got, srcDir)
	}
	if got := ctx.Toolchain(); got != cfg.Toolchain {
		t.Errorf("Toolchain() = %v, want %v", got, cfg.Toolchain)
	}
	if got := ctx.TargetOS(); got != "none" {
		t.Errorf("TargetOS() = %q, want none", got)
	}
	if got := ctx.TargetTriple(); got != "arm-none-eabi" {
		t.Errorf("TargetTriple() = %q, want arm-none-eabi", got)
	}
	if got := ctx.ScriptModulePackage("example.com/sdk", "system/ota"); got != "official/sdk/system/ota" {
		t.Errorf("ScriptModulePackage() = %q, want official/sdk/system/ota", got)
	}
	if got := ctx.ScriptModuleDir("example.com/sdk"); !strings.HasSuffix(got, "sdk") {
		t.Errorf("ScriptModuleDir() = %q, want suffix sdk", got)
	}

	// Standalone DepConfigContext without bound package keeps constructor sourceDir.
	standalone := NewDepConfigContext("demo", "/standalone/dir", nil, nil)
	if got := standalone.RecipeDir(); got != "/standalone/dir" {
		t.Errorf("standalone RecipeDir() = %q, want /standalone/dir", got)
	}
	if got := standalone.SourceDir(); got != "/standalone/dir" {
		t.Errorf("standalone SourceDir() = %q, want /standalone/dir", got)
	}
}
