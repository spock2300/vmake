package api

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/toolchain"
)

func testToolBinaryName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

func newTestRuntimeFixture(t *testing.T) (*Package, BindPhaseFacts, string, string, string, string) {
	t.Helper()
	tmp := t.TempDir()
	recipeDir := filepath.Join(tmp, "recipe")
	srcDir := filepath.Join(tmp, "upstream")
	buildDir := filepath.Join(tmp, "build")
	installDir := filepath.Join(tmp, "install")
	tcRoot := filepath.Join(tmp, "tc")
	tcBin := filepath.Join(tcRoot, "bin")
	for _, d := range []string{recipeDir, srcDir, buildDir, installDir, tcBin} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	for _, tool := range []string{
		"arm-none-eabi-gcc",
		"arm-none-eabi-g++",
		"arm-none-eabi-ar",
		"arm-none-eabi-objcopy",
		"arm-none-eabi-size",
		"arm-none-eabi-objdump",
		"arm-none-eabi-nm",
	} {
		if err := os.WriteFile(filepath.Join(tcBin, testToolBinaryName(tool)), []byte("stub"), 0755); err != nil {
			t.Fatalf("write stub %s: %v", tool, err)
		}
	}

	tc := &toolchain.Toolchain{
		Name:        "arm-none-eabi",
		InstallPath: tcRoot,
		Prefix:      "arm-none-eabi-",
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
		setName("demo").
		setScriptDir(recipeDir)
	_ = BindInitScriptPackage(pkg, "", "", "", map[string]BindScriptModule{
		"example.com/sdk": {ContainerID: "official/sdk", Dir: filepath.Join(tmp, "sdk")},
	}, nil)
	cfg := BindPhaseFacts{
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

func TestBuildAndActionContextRuntimePathsToolchainAndHelpers(t *testing.T) {
	pkg, cfg, recipeDir, srcDir, buildDir, _ := newTestRuntimeFixture(t)
	ctx := NewBuildContext("demo", nil).setPackage(pkg)
	testBindBuildRuntime(ctx, cfg)

	if got := ctx.RecipeDir(); got != recipeDir {
		t.Errorf("RecipeDir() = %q, want %q", got, recipeDir)
	}
	if got := ctx.SourceDir(); got != srcDir {
		t.Errorf("SourceDir() = %q, want %q", got, srcDir)
	}
	if got := ctx.BuildPath("sub", "out.h"); got != filepath.Join(buildDir, "sub", "out.h") {
		t.Errorf("BuildPath() = %q, want %q", got, filepath.Join(buildDir, "sub", "out.h"))
	}
	if got := ctx.ToolchainName(); got != "arm-none-eabi" {
		t.Errorf("ToolchainName() = %q, want arm-none-eabi", got)
	}
	if got := ctx.TargetOS(); got != "none" {
		t.Errorf("TargetOS() = %q, want %q", got, "none")
	}
	if got := ctx.TargetTriple(); got != "arm-none-eabi" {
		t.Errorf("TargetTriple() = %q, want %q", got, "arm-none-eabi")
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
	if got := ctx.ScriptModulePackage("example.com/sdk", "system/ota"); got != "official/sdk/system/ota" {
		t.Errorf("ScriptModulePackage() = %q, want official/sdk/system/ota", got)
	}
	if got := ctx.ScriptModuleDir("example.com/sdk"); !strings.HasSuffix(got, "sdk") {
		t.Errorf("ScriptModuleDir() = %q, want suffix sdk", got)
	}

	ctx.SetCMakeBuildDir("cmbuild").SetStagingDir("cminstall").SetCMakeBuildType("MinSizeRel")
	if got := ctx.CMakeBuildDir(); got != filepath.Join(buildDir, "cmbuild") {
		t.Errorf("CMakeBuildDir() = %q, want %q", got, filepath.Join(buildDir, "cmbuild"))
	}
	if got := ctx.StagingDir(); got != filepath.Join(buildDir, "cminstall") {
		t.Errorf("StagingDir() = %q, want %q", got, filepath.Join(buildDir, "cminstall"))
	}
	if got := ctx.StagingPath("include", "a.h"); got != filepath.Join(buildDir, "cminstall", "include", "a.h") {
		t.Errorf("StagingPath() = %q", got)
	}

	act := BindNewActionContext(ctx, "", "")
	tcBin := filepath.Join(cfg.Toolchain.InstallPath, "bin")
	if got := act.BuildDir(); got != buildDir {
		t.Errorf("act.BuildDir() = %q, want %q", got, buildDir)
	}
	if got := act.CC(); got != filepath.Join(tcBin, testToolBinaryName("arm-none-eabi-gcc")) {
		t.Errorf("act.CC() = %q", got)
	}
	if got := act.CXX(); got != filepath.Join(tcBin, testToolBinaryName("arm-none-eabi-g++")) {
		t.Errorf("act.CXX() = %q", got)
	}
	if got := act.AR(); got != filepath.Join(tcBin, testToolBinaryName("arm-none-eabi-ar")) {
		t.Errorf("act.AR() = %q", got)
	}
	if got := act.ToolPrefix(); got != filepath.ToSlash(filepath.Join(tcBin, "arm-none-eabi-")) {
		t.Errorf("act.ToolPrefix() = %q", got)
	}
	if got := act.ObjCopy(); got != filepath.Join(tcBin, testToolBinaryName("arm-none-eabi-objcopy")) {
		t.Errorf("act.ObjCopy() = %q", got)
	}
	if got := act.Size(); got != filepath.Join(tcBin, testToolBinaryName("arm-none-eabi-size")) {
		t.Errorf("act.Size() = %q", got)
	}
	if got := act.ObjDump(); got != filepath.Join(tcBin, testToolBinaryName("arm-none-eabi-objdump")) {
		t.Errorf("act.ObjDump() = %q", got)
	}
	if got := act.NM(); got != filepath.Join(tcBin, testToolBinaryName("arm-none-eabi-nm")) {
		t.Errorf("act.NM() = %q", got)
	}
	wantDefaults := DefaultBuildFlags("arm-none-eabi", "none")
	if !slices.Equal(act.DefaultCFlags(), wantDefaults.CFlags) ||
		!slices.Equal(act.DefaultCxxFlags(), wantDefaults.CxxFlags) ||
		!slices.Equal(act.DefaultLdFlags(), wantDefaults.LdFlags) {
		t.Errorf("act.Default*Flags() did not match DefaultBuildFlags(arm-none-eabi, none)")
	}
	hostAct := BindNewActionContextForTarget(BindActionInput{
		Name:      "hostdemo",
		Toolchain: &toolchain.Toolchain{Name: "host"},
		Platform:  Platform{OS: "linux"},
	})
	if len(hostAct.DefaultCFlags()) == 0 || len(hostAct.DefaultCxxFlags()) == 0 || len(hostAct.DefaultLdFlags()) == 0 {
		t.Errorf("hostAct.Default*Flags() expected non-empty host defaults")
	}
	if got := act.MergedCFlags("-DEXTRA"); !strings.Contains(got, "-DG_C") || !strings.Contains(got, "-DEXTRA") {
		t.Errorf("act.MergedCFlags() = %q, want -DG_C and -DEXTRA", got)
	}
	if got := act.MergedCxxFlags("-DEXTRA_CXX"); !strings.Contains(got, "-DG_CXX") || !strings.Contains(got, "-DEXTRA_CXX") {
		t.Errorf("act.MergedCxxFlags() = %q, want -DG_CXX and -DEXTRA_CXX", got)
	}
	if got := act.MergedLdFlags("-L/tmp"); !strings.Contains(got, "-Wl,--gc-sections") || !strings.Contains(got, "-L/tmp") {
		t.Errorf("act.MergedLdFlags() = %q, want -Wl,--gc-sections and -L/tmp", got)
	}
	if got := act.CMakeBuildDir(); got != filepath.Join(buildDir, "cmbuild") {
		t.Errorf("act.CMakeBuildDir() = %q", got)
	}
	if got := act.StagingDir(); got != filepath.Join(buildDir, "cminstall") {
		t.Errorf("act.StagingDir() = %q", got)
	}
	if got := act.StagingPath("lib", "liba.a"); got != filepath.Join(buildDir, "cminstall", "lib", "liba.a") {
		t.Errorf("act.StagingPath() = %q", got)
	}
	if args := act.CMakeGlobalFlagsArgs(); len(args) == 0 {
		t.Errorf("act.CMakeGlobalFlagsArgs() expected non-empty args")
	}

	inPlacePkg := NewPackage().setName("inplace").setScriptDir(recipeDir)
	inPlaceCtx := NewBuildContext("inplace", nil).setPackage(inPlacePkg)
	testBindBuildRuntime(inPlaceCtx, BindPhaseFacts{Dirs: PkgDirs{SourceDir: recipeDir}})
	if got := inPlaceCtx.SourceDir(); got != recipeDir {
		t.Errorf("in-place SourceDir() = %q, want %q", got, recipeDir)
	}
}

func TestCleanContextRuntimeMethods(t *testing.T) {
	pkg, cfg, recipeDir, srcDir, buildDir, _ := newTestRuntimeFixture(t)
	ctx := NewCleanContext("demo", nil).setPackage(pkg)
	testBindCleanRuntime(ctx, cfg)

	if got := ctx.RecipeDir(); got != recipeDir {
		t.Errorf("RecipeDir() = %q, want %q", got, recipeDir)
	}
	if got := ctx.SourceDir(); got != srcDir {
		t.Errorf("SourceDir() = %q, want %q", got, srcDir)
	}
	if got := ctx.BuildDir(); got != buildDir {
		t.Errorf("BuildDir() = %q, want %q", got, buildDir)
	}
	if got := ctx.ToolchainName(); got != "arm-none-eabi" {
		t.Errorf("ToolchainName() = %q, want arm-none-eabi", got)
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
	ctx := NewDepConfigContext("demo", recipeDir, nil, nil).setPackage(pkg)
	testBindDepConfigRuntime(ctx, cfg)

	if got := ctx.RecipeDir(); got != recipeDir {
		t.Errorf("RecipeDir() = %q, want %q", got, recipeDir)
	}
	if got := ctx.SourceDir(); got != srcDir {
		t.Errorf("SourceDir() = %q, want %q", got, srcDir)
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
