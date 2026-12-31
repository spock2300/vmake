package build

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/pkg/api"
)

type Linker struct {
	ccPath  string
	cxxPath string
	arPath  string
	run     cmdRunner
}

func NewLinker(tools *ResolvedTools) *Linker {
	return &Linker{
		ccPath:  tools.CC,
		cxxPath: tools.CXX,
		arPath:  tools.AR,
		run:     gnuRunner(tools.env),
	}
}

func (l *Linker) driverPath(cxx bool) string {
	if cxx && l.cxxPath != "" {
		return l.cxxPath
	}
	return l.ccPath
}

type LinkPolicy struct {
	TargetOS      string
	CXX           bool
	VersionScript string
	ExcludeLibs   []string
	SymbolBinding string
}

// Validate rejects symbol-management options the target's object format does
// not support. Version scripts, --exclude-libs and -Bsymbolic are ELF-only.
func (p LinkPolicy) Validate() error {
	if p.TargetOS != "windows" && p.TargetOS != "darwin" {
		return nil
	}
	var unsupported []string
	if p.VersionScript != "" {
		unsupported = append(unsupported, "SetVersionScript")
	}
	if len(p.ExcludeLibs) > 0 {
		unsupported = append(unsupported, "AddExcludeLibs")
	}
	if p.SymbolBinding != "" {
		unsupported = append(unsupported, "SetSymbolBinding")
	}
	if len(unsupported) == 0 {
		return nil
	}
	format := "PE"
	if p.TargetOS == "darwin" {
		format = "Mach-O"
	}
	return fmt.Errorf("%s not supported for %s targets: version scripts, --exclude-libs and -Bsymbolic are ELF-only", strings.Join(unsupported, ", "), format)
}

// isLibraryArtifact reports whether path is a linkable library rather than a
// relocatable object file. MinGW import libraries (libfoo.dll.a) match the .a
// case because filepath.Ext only sees the final extension.
func isLibraryArtifact(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".a", ".so", ".dylib", ".dll", ".lib":
		return true
	}
	return false
}

func isGroupLinkFlag(flag string) bool {
	if strings.HasPrefix(flag, "-L") {
		return true
	}
	return strings.HasPrefix(flag, "-l") && !strings.HasPrefix(flag, "-lazy_") && !strings.HasPrefix(flag, "-lto_")
}

func splitLinkFlags(ldflags []string) (group, other []string) {
	for i := 0; i < len(ldflags); i++ {
		flag := ldflags[i]
		if isGroupLinkFlag(flag) {
			group = append(group, flag)
			if (flag == "-L" || flag == "-l") && i+1 < len(ldflags) {
				i++
				group = append(group, ldflags[i])
			}
		} else {
			other = append(other, flag)
		}
	}
	return group, other
}

// wholeArchiveInput reports whether a linker input belongs inside a
// -Wl,--whole-archive group. A PE DLL and its import library are deliberately
// excluded: whole-archive on an import library force-imports every DLL export,
// defeating --gc-sections and risking duplicate-symbol errors between shared
// deps. Consumers still receive the import library as a normal group input.
func wholeArchiveInput(path string) bool {
	if strings.HasSuffix(strings.ToLower(filepath.Base(path)), ".dll.a") {
		return false
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".a", ".so", ".dylib":
		return true
	}
	return false
}

// importLibraryPath returns the MinGW import library LinkShared emits next to
// a PE shared library, or "" for anything else.
func importLibraryPath(outputPath, targetOS string, kind api.TargetKind) string {
	if kind == api.TargetShared && targetOS == "windows" {
		return outputPath + ".a"
	}
	return ""
}

func (p LinkPolicy) versionScriptFlag() string {
	if p.VersionScript == "" {
		return ""
	}
	return "-Wl,--version-script=" + p.VersionScript
}

func (p LinkPolicy) excludeLibsFlag() string {
	if len(p.ExcludeLibs) == 0 {
		return ""
	}
	return "-Wl,--exclude-libs=" + strings.Join(p.ExcludeLibs, ",")
}

func (p LinkPolicy) bindingFlags() []string {
	switch p.SymbolBinding {
	case "static":
		return []string{"-Wl,-Bsymbolic"}
	case "static-functions":
		return []string{"-Wl,-Bsymbolic-functions"}
	default:
		return nil
	}
}

type binaryLinkInput struct {
	objs         []string
	libs         []string
	ldflags      []string
	outputPath   string
	linkerScript string
}

func (l *Linker) binaryCommand(in binaryLinkInput, policy LinkPolicy, workDir string) (commandSpec, error) {
	return l.binaryCommandHost(runtime.GOOS, in, policy, workDir)
}

func (l *Linker) binaryCommandHost(hostOS string, in binaryLinkInput, policy LinkPolicy, workDir string) (commandSpec, error) {
	if err := policy.Validate(); err != nil {
		return commandSpec{}, err
	}
	if policy.TargetOS == "darwin" {
		return l.machoBinaryCommandHost(hostOS, in, policy.CXX, workDir)
	}
	objs, err := checkedCommandPathsFor(hostOS, workDir, in.objs, "link input")
	if err != nil {
		return commandSpec{}, err
	}
	libs := in.libs
	ldflags := commandFlagsFor(hostOS, workDir, in.ldflags)
	outputPath, err := checkedCommandPathFor(hostOS, workDir, in.outputPath, "-o")
	if err != nil {
		return commandSpec{}, err
	}
	linkerScript, err := checkedCommandPathFor(hostOS, workDir, in.linkerScript, "-T")
	if err != nil {
		return commandSpec{}, err
	}
	policy.VersionScript, err = checkedCommandPathFor(hostOS, workDir, policy.VersionScript, "--version-script")
	if err != nil {
		return commandSpec{}, err
	}
	args := []string{"-o", outputPath}
	if linkerScript != "" {
		args = append(args, "-T", linkerScript)
	}
	if vs := policy.versionScriptFlag(); vs != "" {
		args = append(args, vs)
	}
	if el := policy.excludeLibsFlag(); el != "" {
		args = append(args, el)
	}
	var objFiles, libFiles []string
	for _, path := range objs {
		if wholeArchiveInput(path) {
			libFiles = append(libFiles, path)
		} else {
			objFiles = append(objFiles, path)
		}
	}
	groupFlags, otherFlags := splitLinkFlags(ldflags)
	if len(objFiles)+len(libFiles)+len(libs)+len(groupFlags) > 0 {
		args = append(args, "-Wl,--start-group")
		args = append(args, objFiles...)
		if len(libFiles) > 0 {
			args = append(args, "-Wl,--whole-archive")
			args = append(args, libFiles...)
			args = append(args, "-Wl,--no-whole-archive")
		}
		for _, lib := range libs {
			args = append(args, "-l"+lib)
		}
		args = append(args, groupFlags...)
		args = append(args, "-Wl,--end-group")
	}
	args = append(args, otherFlags...)
	args = append(args, policy.bindingFlags()...)
	return commandSpec{Program: l.driverPath(policy.CXX), Args: args}, nil
}

func (l *Linker) machoBinaryCommandHost(hostOS string, in binaryLinkInput, cxx bool, workDir string) (commandSpec, error) {
	if in.linkerScript != "" {
		return commandSpec{}, fmt.Errorf("linker scripts are not supported for Mach-O targets")
	}
	objs, err := checkedCommandPathsFor(hostOS, workDir, in.objs, "link input")
	if err != nil {
		return commandSpec{}, err
	}
	libs := in.libs
	ldflags := commandFlagsFor(hostOS, workDir, in.ldflags)
	outputPath, err := checkedCommandPathFor(hostOS, workDir, in.outputPath, "-o")
	if err != nil {
		return commandSpec{}, err
	}
	args := []string{"-o", outputPath}
	var objectFiles, staticArchives, dynamicLibs []string
	for _, path := range objs {
		switch strings.ToLower(filepath.Ext(path)) {
		case ".a":
			staticArchives = append(staticArchives, path)
		case ".dylib", ".so":
			dynamicLibs = append(dynamicLibs, path)
		default:
			objectFiles = append(objectFiles, path)
		}
	}
	groupFlags, otherFlags := splitLinkFlags(ldflags)
	args = append(args, objectFiles...)
	for _, archive := range staticArchives {
		args = append(args, "-Xlinker", "-force_load", "-Xlinker", archive)
	}
	args = append(args, dynamicLibs...)
	if len(dynamicLibs) > 0 {
		dirs := append(machoDylibDirs(dynamicLibs), "@loader_path", "@loader_path/../lib")
		args = append(args, machoRPathArgs(dirs)...)
	}
	for _, lib := range libs {
		args = append(args, "-l"+lib)
	}
	args = append(args, groupFlags...)
	args = append(args, otherFlags...)
	return commandSpec{Program: l.driverPath(cxx), Args: args}, nil
}

func machoDylibDirs(paths []string) []string {
	var dirs []string
	for _, path := range paths {
		switch strings.ToLower(filepath.Ext(path)) {
		case ".dylib", ".so":
			dirs = append(dirs, filepath.Dir(path))
		}
	}
	return dirs
}

func machoRPathArgs(dirs []string) []string {
	var args []string
	seen := make(map[string]bool, len(dirs))
	for _, dir := range dirs {
		if dir == "" || seen[dir] {
			continue
		}
		seen[dir] = true
		args = append(args, "-Xlinker", "-rpath", "-Xlinker", dir)
	}
	return args
}

func (l *Linker) staticCommand(objs []string, outputPath, workDir string) (commandSpec, error) {
	return l.staticCommandHost(runtime.GOOS, objs, outputPath, workDir)
}

func (l *Linker) staticCommandHost(hostOS string, objs []string, outputPath, workDir string) (commandSpec, error) {
	outArg, err := checkedCommandPathFor(hostOS, workDir, outputPath, "archive output")
	if err != nil {
		return commandSpec{}, err
	}
	objArgs, err := checkedCommandPathsFor(hostOS, workDir, objs, "archive input")
	if err != nil {
		return commandSpec{}, err
	}
	args := []string{"rcs", outArg}
	return commandSpec{Program: l.arPath, Args: append(args, objArgs...)}, nil
}

func hasDarwinInstallName(flags []string) bool {
	for _, flag := range flags {
		if flag == "-install_name" || flag == "-dylib_install_name" {
			return true
		}
		if rest, ok := strings.CutPrefix(flag, "-Wl,"); ok {
			for _, token := range strings.Split(rest, ",") {
				if token == "-install_name" || token == "-dylib_install_name" {
					return true
				}
			}
		}
	}
	return false
}

func (l *Linker) sharedCommand(objs, ldflags []string, outputPath string, policy LinkPolicy, workDir string) (commandSpec, error) {
	return l.sharedCommandHost(runtime.GOOS, objs, ldflags, outputPath, policy, workDir)
}

func (l *Linker) sharedCommandHost(hostOS string, objs, ldflags []string, outputPath string, policy LinkPolicy, workDir string) (commandSpec, error) {
	if err := policy.Validate(); err != nil {
		return commandSpec{}, err
	}
	var err error
	objs, err = checkedCommandPathsFor(hostOS, workDir, objs, "link input")
	if err != nil {
		return commandSpec{}, err
	}
	ldflags = commandFlagsFor(hostOS, workDir, ldflags)
	rawOutput := outputPath
	outputPath, err = checkedCommandPathFor(hostOS, workDir, rawOutput, "-o")
	if err != nil {
		return commandSpec{}, err
	}
	policy.VersionScript, err = checkedCommandPathFor(hostOS, workDir, policy.VersionScript, "--version-script")
	if err != nil {
		return commandSpec{}, err
	}
	filtered := make([]string, 0, len(ldflags))
	for _, flag := range ldflags {
		if flag != "-pie" && flag != "-no-pie" {
			filtered = append(filtered, flag)
		}
	}
	driverFlag := "-shared"
	if policy.TargetOS == "darwin" {
		driverFlag = "-dynamiclib"
	}
	args := []string{driverFlag, "-o", outputPath}
	if policy.TargetOS == "darwin" && !hasDarwinInstallName(filtered) {
		args = append(args, "-Xlinker", "-install_name", "-Xlinker", "@rpath/"+filepath.Base(outputPath))
	}
	if policy.TargetOS == "windows" {
		implibArg, err := checkedCommandPathFor(hostOS, workDir, rawOutput+".a", "--out-implib")
		if err != nil {
			return commandSpec{}, err
		}
		args = append(args, "-Wl,--out-implib="+implibArg)
	}
	if vs := policy.versionScriptFlag(); vs != "" {
		args = append(args, vs)
	}
	if el := policy.excludeLibsFlag(); el != "" {
		args = append(args, el)
	}
	args = append(args, objs...)
	if policy.TargetOS == "darwin" {
		if dirs := machoDylibDirs(objs); len(dirs) > 0 {
			args = append(args, machoRPathArgs(append(dirs, "@loader_path"))...)
		}
	}
	args = append(args, filtered...)
	args = append(args, policy.bindingFlags()...)
	return commandSpec{Program: l.driverPath(policy.CXX), Args: args}, nil
}

func relocatableLinkFlags(flagGroups ...[]string) []string {
	var out []string
	seenSingle := make(map[string]bool)
	seenPair := make(map[[2]string]bool)

	addSingle := func(flag string) {
		if flag != "" {
			appendUnique(&out, seenSingle, flag)
		}
	}
	addPair := func(flag, val string) {
		key := [2]string{flag, val}
		if seenPair[key] {
			return
		}
		seenPair[key] = true
		out = append(out, flag, val)
	}

	for _, flags := range flagGroups {
		for i := 0; i < len(flags); i++ {
			flag := flags[i]
			switch flag {
			case "--target", "-target", "-B", "-fuse-ld", "--ld-path", "--sysroot", "-isysroot", "--gcc-toolchain":
				if i+1 < len(flags) {
					addPair(flag, flags[i+1])
					i++
				}
				continue
			case "-T", "--script", "-o", "-Map", "-install_name", "-dylib_install_name",
				"-soname", "--soname", "-h", "-rpath", "--rpath", "-rpath-link", "--rpath-link",
				"-framework", "-weak_framework", "-reexport_framework", "-lazy_framework",
				"-L", "-l", "--library", "--library-path", "-Xlinker", "-u", "--undefined",
				"-e", "--entry", "-z", "--out-implib", "-specs", "--specs",
				"-I", "-isystem", "-iquote", "-include", "-D", "-U", "-MF", "-MT", "-MQ":
				if i+1 < len(flags) {
					i++
				}
				continue
			case "-m32", "-m64", "-mthumb", "-marm", "-EB", "-EL", "-mbig-endian", "-mlittle-endian":
				addSingle(flag)
				continue
			}

			switch {
			case strings.HasPrefix(flag, "--target="),
				strings.HasPrefix(flag, "-B") && len(flag) > 2,
				strings.HasPrefix(flag, "-fuse-ld="),
				strings.HasPrefix(flag, "--ld-path="),
				strings.HasPrefix(flag, "--sysroot="),
				strings.HasPrefix(flag, "-isysroot") && len(flag) > len("-isysroot"),
				strings.HasPrefix(flag, "--gcc-toolchain="),
				strings.HasPrefix(flag, "-march="),
				strings.HasPrefix(flag, "-mabi="),
				strings.HasPrefix(flag, "-mcpu="):
				addSingle(flag)
			}
		}
	}
	return out
}

func (l *Linker) objectCommand(objs, cflags, ldflags []string, outputPath, workDir string) (commandSpec, error) {
	return l.objectCommandHost(runtime.GOOS, objs, cflags, ldflags, outputPath, workDir)
}

func (l *Linker) objectCommandHost(hostOS string, objs, cflags, ldflags []string, outputPath, workDir string) (commandSpec, error) {
	outArg, err := checkedCommandPathFor(hostOS, workDir, outputPath, "-o")
	if err != nil {
		return commandSpec{}, err
	}
	objArgs, err := checkedCommandPathsFor(hostOS, workDir, objs, "link input")
	if err != nil {
		return commandSpec{}, err
	}
	args := []string{"-r", "-nostdlib"}
	driverFlags := commandFlagsFor(hostOS, workDir, relocatableLinkFlags(cflags, ldflags))
	args = append(args, driverFlags...)
	args = append(args, "-o", outArg)
	return commandSpec{Program: l.ccPath, Args: append(args, objArgs...)}, nil
}

func (l *Linker) execute(ctx context.Context, command commandSpec, outputPath, workDir string, archive bool) error {
	absolute := resolveWorkPath(workDir, outputPath)
	if err := fs.EnsureParentDir(absolute); err != nil {
		return err
	}
	if err := ensureResponseFile(ctx, command.response); err != nil {
		return err
	}
	if archive {
		if err := os.Remove(absolute); err != nil && !os.IsNotExist(err) {
			return err
		}
	} else if info, err := os.Lstat(absolute); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if err := os.Remove(absolute); err != nil {
			return err
		}
	}
	_, err := l.run(command.Program, workDir, command.Args...)
	return err
}
