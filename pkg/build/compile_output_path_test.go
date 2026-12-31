package build

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestWindowsUnifiedToolPathsFoldExternalAndKeepLocal(t *testing.T) {
	root := "/vmake-tool-paths"
	if runtime.GOOS == "windows" {
		root = `C:\vmake-tool-paths`
	}
	// Deep package directory whose relative path to sibling out/ would climb
	// eight ".." components if not folded to a clean absolute path.
	workDir := filepath.Join(root, "a", "b", "c", "d", "e", "f", "g", "h")
	outDir := filepath.Join(root, "out")
	extInc := filepath.Join(root, "deps", "inc")
	rspDir := filepath.Join(outDir, "state", "rsp")
	objPath := filepath.Join(outDir, "obj", "0123456789ab", "driver.o")
	localObj := filepath.Join(workDir, "build", "k", "obj", "0123456789ab", "local.o")

	c := &Compiler{ccPath: "arm-none-eabi-gcc", cxxPath: "arm-none-eabi-g++", targetOS: "none"}
	opts := &CompileOptions{
		Language: "c",
		Includes: []string{"include", extInc},
		CFlags:   []string{"-O2", "-I../sibling/inc"},
		rspDir:   rspDir,
	}

	// External output/dep/rsp/includes fold directly to clean slash-absolute
	// paths regardless of whether workDir + rel would be < 260 or >= 260.
	extPlan, err := c.planCompileHost("windows", "src/driver.c", objPath, opts, workDir)
	if err != nil {
		t.Fatalf("external planCompileHost: %v", err)
	}
	extCmd := extPlan.Commands[0]
	if got, want := extCmd.Args[slices.Index(extCmd.Args, "-o")+1], filepath.ToSlash(objPath); got != want {
		t.Errorf("external -o = %q, want %q", got, want)
	}
	if got, want := extCmd.Args[slices.Index(extCmd.Args, "-MF")+1], filepath.ToSlash(objPath+".d"); got != want {
		t.Errorf("external -MF = %q, want %q", got, want)
	}
	if extCmd.response == nil {
		t.Fatal("expected Windows compile options response file")
	}
	wantRspPrefix := "@" + filepath.ToSlash(rspDir) + "/"
	if rspArg := extCmd.Args[len(extCmd.Args)-2]; !strings.HasPrefix(rspArg, wantRspPrefix) || strings.Contains(rspArg, "..") {
		t.Errorf("external @response = %q, want clean prefix %q", rspArg, wantRspPrefix)
	}
	for _, want := range []string{
		"-Iinclude",
		"-I" + filepath.ToSlash(extInc),
		"-I" + filepath.ToSlash(filepath.Join(filepath.Dir(workDir), "sibling", "inc")),
	} {
		if !slices.Contains(extPlan.Display.Args, want) {
			t.Errorf("display args missing %q in %v", want, extPlan.Display.Args)
		}
	}

	// Two packages at different directory depths sharing external includes and
	// flags must produce identical response files.
	shallowWork := filepath.Join(root, "a")
	shallowPlan, err := c.planCompileHost("windows", "src/driver.c", objPath, &CompileOptions{
		Language: "c",
		Includes: []string{"include", extInc},
		CFlags:   []string{"-O2"},
		rspDir:   rspDir,
	}, shallowWork)
	if err != nil {
		t.Fatal(err)
	}
	deepPlan, err := c.planCompileHost("windows", "src/driver.c", objPath, &CompileOptions{
		Language: "c",
		Includes: []string{"include", extInc},
		CFlags:   []string{"-O2"},
		rspDir:   rspDir,
	}, workDir)
	if err != nil {
		t.Fatal(err)
	}
	if shallowPlan.Commands[0].response.path != deepPlan.Commands[0].response.path {
		t.Errorf("packages at different depths did not share response file: %s vs %s",
			shallowPlan.Commands[0].response.path, deepPlan.Commands[0].response.path)
	}

	// Local paths inside workDir remain concise relative paths.
	localRspDir := filepath.Join(workDir, "build", "k", "state", "rsp")
	localPlan, err := c.planCompileHost("windows", "src/local.c", localObj, &CompileOptions{
		Language: "c",
		CFlags:   []string{"-O2"},
		rspDir:   localRspDir,
	}, workDir)
	if err != nil {
		t.Fatalf("local planCompileHost: %v", err)
	}
	if got, want := localPlan.Commands[0].Args[slices.Index(localPlan.Commands[0].Args, "-o")+1], "build/k/obj/0123456789ab/local.o"; got != want {
		t.Errorf("local -o = %q, want %q", got, want)
	}
	if rspArg := localPlan.Commands[0].Args[len(localPlan.Commands[0].Args)-2]; !strings.HasPrefix(rspArg, "@build/k/state/rsp/") {
		t.Errorf("local @response = %q, want @build/k/state/rsp/...", rspArg)
	}
}

func TestWindowsAssemblyAndLinkerToolPaths(t *testing.T) {
	root := "/vmake-asm-link"
	if runtime.GOOS == "windows" {
		root = `C:\vmake-asm-link`
	}
	workDir := filepath.Join(root, "a", "b", "c", "d", "e", "f", "g", "h")
	outDir := filepath.Join(root, "out")
	rspDir := filepath.Join(outDir, "state", "rsp")
	objPath := filepath.Join(outDir, "startup.o")
	depPath := objPath + ".d"

	gcc := &Compiler{ccPath: "arm-none-eabi-gcc", cxxPath: "arm-none-eabi-g++", targetOS: "none"}
	for _, lang := range []string{"asm", "asm-cpp"} {
		t.Run("gcc-"+lang, func(t *testing.T) {
			plan, err := gcc.planCompileHost("windows", "src.S", objPath, &CompileOptions{Language: lang, rspDir: rspDir}, workDir)
			if err != nil {
				t.Fatal(err)
			}
			args := plan.Commands[0].Args
			if got, want := args[slices.Index(args, "-o")+1], filepath.ToSlash(objPath); got != want {
				t.Errorf("-o = %q, want %q", got, want)
			}
			md := slices.Index(args, "--MD")
			if md < 0 || md+2 >= len(args) {
				t.Fatalf("missing --MD in %v", args)
			}
			wantMD := filepath.ToSlash(depPath)
			if lang == "asm-cpp" {
				wantMD = filepath.ToSlash(depPath + ".as")
				if got, want := args[slices.Index(args, "-MF")+1], filepath.ToSlash(depPath); got != want {
					t.Errorf("-MF = %q, want %q", got, want)
				}
			}
			if got := args[md+2]; got != wantMD {
				t.Errorf("--MD = %q, want %q", got, wantMD)
			}
		})
	}

	t.Run("clang-asm-cpp", func(t *testing.T) {
		clang := &Compiler{ccPath: "clang", cxxPath: "clang++", clangCC: true, targetOS: "none"}
		plan, err := clang.planCompileHost("windows", "src.S", objPath, &CompileOptions{Language: "asm-cpp", rspDir: rspDir}, workDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Commands) != 2 {
			t.Fatalf("commands = %d, want 2", len(plan.Commands))
		}
		pp := plan.Commands[0].Args
		if got, want := pp[slices.Index(pp, "-MF")+1], filepath.ToSlash(depPath+".pp"); got != want {
			t.Errorf("preprocess -MF = %q, want %q", got, want)
		}
		if got, want := pp[slices.Index(pp, "-o")+1], filepath.ToSlash(objPath+".s"); got != want {
			t.Errorf("preprocess -o = %q, want %q", got, want)
		}
		as := plan.Commands[1].Args
		if got, want := as[slices.Index(as, "-o")+1], filepath.ToSlash(objPath); got != want {
			t.Errorf("assembler -o = %q, want %q", got, want)
		}
	})

	t.Run("linker-and-archiver-fold-external-paths", func(t *testing.T) {
		l := &Linker{ccPath: "arm-none-eabi-gcc", cxxPath: "arm-none-eabi-g++", arPath: "arm-none-eabi-ar"}
		archivePath := filepath.Join(outDir, "libdriver.a")
		arCmd, err := l.staticCommandHost("windows", []string{objPath}, archivePath, workDir)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := arCmd.Args[1], filepath.ToSlash(archivePath); got != want {
			t.Errorf("ar output = %q, want %q", got, want)
		}
		if got, want := arCmd.Args[2], filepath.ToSlash(objPath); got != want {
			t.Errorf("ar input = %q, want %q", got, want)
		}
		hoisted, err := linkCommandForHost("windows", workDir, rspDir, arCmd)
		if err != nil {
			t.Fatal(err)
		}
		if len(hoisted.Args) != 1 || strings.Contains(hoisted.Args[0], "..") {
			t.Errorf("hoisted ar response arg = %v, want clean absolute @path", hoisted.Args)
		}

		binOut := filepath.Join(outDir, "firmware.elf")
		ldScript := filepath.Join(root, "boards", "stm32.ld")
		binCmd, err := l.binaryCommandHost("windows", binaryLinkInput{
			objs:         []string{objPath, archivePath},
			outputPath:   binOut,
			linkerScript: ldScript,
		}, LinkPolicy{TargetOS: "none"}, workDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{filepath.ToSlash(binOut), filepath.ToSlash(ldScript), filepath.ToSlash(objPath), filepath.ToSlash(archivePath)} {
			if !slices.Contains(binCmd.Args, want) {
				t.Errorf("binary link args missing %q in %v", want, binCmd.Args)
			}
		}

		dllOut := filepath.Join(outDir, "plugin.dll")
		shCmd, err := l.sharedCommandHost("windows", []string{objPath}, nil, dllOut, LinkPolicy{TargetOS: "windows"}, workDir)
		if err != nil {
			t.Fatal(err)
		}
		wantImplib := "-Wl,--out-implib=" + filepath.ToSlash(dllOut+".a")
		if !slices.Contains(shCmd.Args, wantImplib) {
			t.Errorf("shared link args missing %q in %v", wantImplib, shCmd.Args)
		}
	})
}

func TestWindowsToolPathMaxPathUTF16BoundaryAndErrors(t *testing.T) {
	root := "/vmake-utf16-\U0001F600"
	if runtime.GOOS == "windows" {
		root = `C:\vmake-utf16-` + "\U0001F600"
	}
	workDir := filepath.Join(root, "pkg")
	outDir := filepath.Join(root, "out")
	outSlash := filepath.ToSlash(outDir)

	// Exact 259 UTF-16 units fits; 260 UTF-16 units fails closed.
	for _, units := range []int{259, 260} {
		fixed := utf16Units(outSlash) + 1 + len(".o")
		name := strings.Repeat("中", units-fixed) + ".o"
		objPath := filepath.Join(outDir, name)
		if got := utf16Units(filepath.ToSlash(objPath)); got != units {
			t.Fatalf("fixture units = %d, want %d", got, units)
		}
		got, err := checkedCommandPathFor("windows", workDir, objPath, "-o")
		if units < windowsMaxPathUnits {
			if err != nil {
				t.Fatalf("259 UTF-16 units should fit: %v", err)
			}
			if got != filepath.ToSlash(objPath) {
				t.Errorf("got %q, want %q", got, filepath.ToSlash(objPath))
			}
		} else {
			if err == nil {
				t.Fatal("expected error at 260 UTF-16 units")
			}
			for _, want := range []string{"-o", "UTF-16", "260", "shorten"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q missing %q", err, want)
				}
			}
		}
	}

	// Verify compile -MF, @response, and linker also fail closed >= 260 units.
	longRoot := "/vmake-too-long-" + strings.Repeat("r", windowsMaxPathUnits)
	if runtime.GOOS == "windows" {
		longRoot = `C:\vmake-too-long-` + strings.Repeat("r", windowsMaxPathUnits)
	}
	c := &Compiler{ccPath: "cc", cxxPath: "c++", targetOS: "none"}
	if _, err := c.planCompileHost("windows", "src.c", filepath.Join(longRoot, "file.o"), &CompileOptions{Language: "c"}, workDir); err == nil || !strings.Contains(err.Error(), "-o") {
		t.Fatalf("expected compile -o MAX_PATH error, got %v", err)
	}
	if _, err := c.planCompileHost("windows", "src.c", filepath.Join(outDir, "ok.o"), &CompileOptions{
		Language: "c",
		CFlags:   []string{"-O2"},
		rspDir:   filepath.Join(longRoot, "rsp"),
	}, workDir); err == nil || !strings.Contains(err.Error(), "@response") {
		t.Fatalf("expected @response MAX_PATH error, got %v", err)
	}
	l := &Linker{ccPath: "cc", arPath: "ar"}
	if _, err := l.staticCommandHost("windows", []string{filepath.Join(longRoot, "a.o")}, filepath.Join(outDir, "lib.a"), workDir); err == nil || !strings.Contains(err.Error(), "archive input") {
		t.Fatalf("expected archive input MAX_PATH error, got %v", err)
	}
	if _, err := linkCommandForHost("windows", workDir, filepath.Join(longRoot, "rsp"), commandSpec{Program: "ar", Args: []string{"rcs", "a.a", "a.o"}}); err == nil || !strings.Contains(err.Error(), "@response") {
		t.Fatalf("expected link @response MAX_PATH error, got %v", err)
	}
}

func TestSchedulerInjectsFilePrefixMapAndStripsMachinePaths(t *testing.T) {
	tool, err := exec.LookPath("gcc")
	if err != nil {
		tool, err = exec.LookPath("clang")
	}
	if err != nil {
		t.Skip("gcc/clang unavailable")
	}
	ar, err := exec.LookPath("ar")
	if err != nil {
		t.Skip("ar unavailable")
	}

	rawRoot := t.TempDir()
	root, err := filepath.EvalSymlinks(rawRoot)
	if err != nil {
		root = rawRoot
	}
	projDir := filepath.Join(root, "secret_machine_root", "project")
	recipeDir := filepath.Join(root, "secret_vmake_home", "repos", "official", "packages", "d", "demo")
	srcDir := filepath.Join(projDir, ".vmake_deps", "src", "official", "demo", "src")
	buildDir := filepath.Join(projDir, ".vmake_deps", "out", "official", "demo", "0123456789abcdef", "build")
	for _, d := range []string{recipeDir, srcDir, buildDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	srcFile := filepath.Join(srcDir, "probe.c")
	if err := os.WriteFile(srcFile, []byte("const char *vmake_file_probe(void) { return __FILE__; }\n"), 0644); err != nil {
		t.Fatal(err)
	}

	target := makeTargetWithDeps("demo").SetKind(api.TargetStatic).AddFiles(srcFile)
	graph, err := NewBuildGraph(makeTargets("official/demo", target), nil)
	if err != nil {
		t.Fatal(err)
	}
	tc := &toolchain.Toolchain{Name: "test", Tools: toolchain.Tools{CC: tool, AR: ar}}
	s := makeTestScheduler(testSchedulerSpec{
		Graph:     graph,
		Toolchain: tc,
		Tools:     &ResolvedTools{CC: tool, AR: ar, env: tc.CommandEnv()},
		Packages: map[string]PackageSpec{
			"official/demo": {
				SourceDir: srcDir,
				Layout: &PackageLayout{
					Dirs:     api.PkgDirs{RecipeDir: recipeDir, BuildDir: buildDir},
					BuildKey: "0123456789abcdef",
					Ready:    true,
				},
			},
		},
		RootDir: projDir,
	})
	if err := s.Build("official/demo:demo"); err != nil {
		t.Fatal(err)
	}

	// Verify compile_commands.json carries -ffile-prefix-map and the compiled
	// archive does not embed secret_machine_root or secret_vmake_home.
	if len(s.ccWriter.commands) != 1 {
		t.Fatalf("compile commands = %d, want 1", len(s.ccWriter.commands))
	}
	hasPrefixMap := false
	for _, arg := range s.ccWriter.commands[0].Arguments {
		if strings.HasPrefix(arg, "-ffile-prefix-map=") {
			hasPrefixMap = true
		}
	}
	if !hasPrefixMap {
		t.Fatalf("expected -ffile-prefix-map in %v", s.ccWriter.commands[0].Arguments)
	}

	archiveBytes, err := os.ReadFile(filepath.Join(buildDir, "libdemo.a"))
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"secret_machine_root", "secret_vmake_home"} {
		if bytes.Contains(archiveBytes, []byte(forbidden)) {
			t.Errorf("compiled archive leaked machine path %q", forbidden)
		}
	}
	if !bytes.Contains(archiveBytes, []byte(".vmake_deps/src/official/demo/src/probe.c")) {
		t.Errorf("compiled archive missing mapped project-relative __FILE__ path")
	}

	// Directory paths containing '=' must be skipped so Clang's first-'='
	// parser cannot corrupt __FILE__.
	if maps := compilePrefixMapsFor("linux", "/safe/root", "/bad=eq/dir"); slices.ContainsFunc(maps, func(m string) bool { return strings.Contains(m, "bad=eq") }) {
		t.Errorf("compilePrefixMapsFor kept '=' directory: %v", maps)
	}
}

func TestWindowsPostLinkExternalBuildDirAndMaxPath(t *testing.T) {
	root := "/vmake-postlink"
	if runtime.GOOS == "windows" {
		root = `C:\vmake-postlink`
	}
	recipeDir := filepath.Join(root, "sub", "pkg")
	buildDir := LocalBuildDir(root, "//sub/pkg", "0123456789abcdef")
	output := filepath.Join(buildDir, "firmware")

	target := api.BindNewTestTarget("firmware").SetKind(api.TargetBinary).
		AddPostLink("objcopy", "-O", "binary", "{output}", "./{output}.bin", "--add-gnu-debuglink=$builddir/fw.dbg").
		AddOutputs("./{output}.bin")
	if got, want := postLinkOutputPaths(target, recipeDir, output), []string{output + ".bin"}; !slices.Equal(got, want) {
		t.Fatalf("postLinkOutputPaths = %v, want %v", got, want)
	}
	args, err := expandPostLinkArgsHost("windows", api.BindTargetPostLinkSteps(target)[0].Args, recipeDir, output)
	if err != nil {
		t.Fatalf("expandPostLinkArgsHost: %v", err)
	}
	wantArgs := []string{
		"-O", "binary",
		filepath.ToSlash(output),
		filepath.ToSlash(output + ".bin"),
		"--add-gnu-debuglink=" + filepath.ToSlash(filepath.Join(buildDir, "fw.dbg")),
	}
	if !slices.Equal(args, wantArgs) {
		t.Fatalf("post-link args = %v, want %v", args, wantArgs)
	}

	longOut := filepath.Join("/vmake-postlink-"+strings.Repeat("p", windowsMaxPathUnits), "firmware")
	if runtime.GOOS == "windows" {
		longOut = filepath.Join(`C:\vmake-postlink-`+strings.Repeat("p", windowsMaxPathUnits), "firmware")
	}
	if _, err := expandPostLinkArgsHost("windows", []string{"{output}.hex"}, recipeDir, longOut); err == nil || !strings.Contains(err.Error(), "post-link") {
		t.Fatalf("expected post-link MAX_PATH error, got %v", err)
	}
}

func TestWindowsInteriorDotDotFlagsAndPrefixMapOverrides(t *testing.T) {
	root := "/vmake-flags"
	if runtime.GOOS == "windows" {
		root = `C:\vmake-flags`
	}
	workDir := filepath.Join(root, "a", "b", "pkg")
	gotFlags, err := checkedCommandFlagsFor("windows", workDir, []string{
		"-I./../inc",
		"-Isub/../../shared",
		"../lib/ext.a",
		"-O2",
	})
	if err != nil {
		t.Fatalf("checkedCommandFlagsFor: %v", err)
	}
	wantFlags := []string{
		"-I" + filepath.ToSlash(filepath.Join(root, "a", "b", "inc")),
		"-I" + filepath.ToSlash(filepath.Join(root, "a", "b", "shared")),
		filepath.ToSlash(filepath.Join(root, "a", "b", "lib", "ext.a")),
		"-O2",
	}
	if !slices.Equal(gotFlags, wantFlags) {
		t.Fatalf("flags = %v, want %v", gotFlags, wantFlags)
	}

	longFlag := "-I" + filepath.Join(root, strings.Repeat("i", windowsMaxPathUnits))
	if _, err := checkedCommandFlagsFor("windows", workDir, []string{longFlag}); err == nil || !strings.Contains(err.Error(), "-I") {
		t.Fatalf("expected -I MAX_PATH error, got %v", err)
	}

	// User-supplied -ffile-prefix-map for the same old prefix suppresses VMake's
	// default mapping so GCC (last-wins) and Clang (first-wins) agree.
	for _, clang := range []bool{false, true} {
		opts := &CompileOptions{
			Language:   "c",
			PrefixMaps: []string{"/proj=."},
			clang:      clang,
		}
		args := BuildCompileArgs(opts, "a.o", "a.c", []string{"-ffile-prefix-map=/proj=/custom"}, "")
		if slices.Contains(args, "-ffile-prefix-map=/proj=.") || !slices.Contains(args, "-ffile-prefix-map=/proj=/custom") {
			t.Fatalf("clang=%v: user prefix-map override not respected: %v", clang, args)
		}
	}
}
