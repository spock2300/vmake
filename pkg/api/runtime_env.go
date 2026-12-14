package api

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/spock2300/vmake/internal/buildruntime"
	cmake "github.com/spock2300/vmake/internal/cmake"
	"github.com/spock2300/vmake/internal/exec"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type runtimeEnv struct {
	draftCheck     bool
	declaringBuild bool
	BindPhaseState
	executedHelperStages *atomic.Int64
	flagsMu              sync.RWMutex
	cmakeMu              sync.Mutex
	cfgVals              map[string]any
	cmakeBuildDir        string
	cmakeInstallDir      string
	cmakeConfig          string
}

func newRuntimeEnv(pkgName string, cfgVals map[string]any) runtimeEnv {
	return runtimeEnv{
		BindPhaseState:       BindPhaseState{pkgName: pkgName},
		executedHelperStages: new(atomic.Int64),
		cfgVals:              cfgVals,
	}
}

func (r *runtimeEnv) targetOS() string {
	return r.platform.OSOrHost()
}

func (r *runtimeEnv) targetTriple() string {
	return r.platform.Triple
}

func (r *runtimeEnv) sourceDir(pkg *Package) string {
	if r.srcCodeDir != "" {
		return r.srcCodeDir
	}
	if r.dirs.SourceDir != "" {
		return r.dirs.SourceDir
	}
	if pkg != nil {
		return pkg.RecipeDir()
	}
	return ""
}

func (r *runtimeEnv) recipeDir(pkg *Package) string {
	if pkg != nil {
		if dir := pkg.RecipeDir(); dir != "" {
			return dir
		}
	}
	return r.dirs.SourceDir
}

func (r *runtimeEnv) buildPath(elem ...string) string {
	base := r.dirs.BuildDir
	if base == "" {
		base = buildDirPlaceholder
	}
	if len(elem) == 0 {
		return base
	}
	parts := make([]string, 0, len(elem)+1)
	parts = append(parts, base)
	parts = append(parts, elem...)
	return filepath.Join(parts...)
}

func (r *runtimeEnv) visibilityFlags() (cflags, cxxflags []string) {
	if !r.defaultVisibilityHidden {
		return nil, nil
	}
	return []string{"-fvisibility=hidden"}, []string{"-fvisibility=hidden", "-fvisibility-inlines-hidden"}
}

func requireCompilerAccess(pkg, op string, independent bool) {
	if independent {
		fatalScript(pkg, op, "compiler-independent package cannot request the C/C++ toolchain")
	}
}

func (r *runtimeEnv) toolchainFor(op string) *toolchain.Toolchain {
	requireCompilerAccess(r.pkgName, op, r.compilerIndependent)
	if r.tc == nil {
		fatalScript(r.pkgName, op, "no toolchain is bound in %s", r.phase)
	}
	return r.tc
}

func (r *runtimeEnv) validateHostCToolchain(op string) {
	r.toolchainFor(op)
	if !r.hostPackage {
		return
	}
	if r.tc == nil {
		fatalScript(r.pkgName, op, "host package %s requires a valid host C/C++ toolchain", r.pkgName)
	}
	if errs := toolchain.ValidateToolchain(r.tc); len(errs) > 0 {
		fatalScript(r.pkgName, op, "host package %s requires a valid host C/C++ toolchain (%s): %v", r.pkgName, r.tc.Name, errs[0])
	}
}

func (r *runtimeEnv) cc() string {
	r.validateHostCToolchain("CC")
	return r.tc.Tools.CC
}

func (r *runtimeEnv) cxx() string {
	r.validateHostCToolchain("CXX")
	return r.tc.Tools.CXX
}

func (r *runtimeEnv) ar() string {
	r.validateHostCToolchain("AR")
	return r.tc.Tools.AR
}

func (r *runtimeEnv) prefix() string { return r.toolchainFor("Prefix").Prefix }

func (r *runtimeEnv) cflags() string {
	return strings.Join(DefaultBuildFlags(r.toolchainFor("CFlags").Name, r.targetOS()).CFlags, " ")
}

func (r *runtimeEnv) cxxflags() string {
	return strings.Join(DefaultBuildFlags(r.toolchainFor("CXXFlags").Name, r.targetOS()).CxxFlags, " ")
}

func (r *runtimeEnv) ldflags() string {
	return strings.Join(DefaultBuildFlags(r.toolchainFor("LDFlags").Name, r.targetOS()).LdFlags, " ")
}

func (r *runtimeEnv) objcopy() string {
	r.validateHostCToolchain("ObjCopy")
	return r.tc.Tools.OBJCOPY
}

func (r *runtimeEnv) size() string {
	r.validateHostCToolchain("Size")
	return r.tc.Tools.SIZE
}

func (r *runtimeEnv) objdump() string {
	r.validateHostCToolchain("ObjDump")
	return r.tc.Tools.OBJDUMP
}

func (r *runtimeEnv) nm() string {
	r.validateHostCToolchain("NM")
	return r.tc.Tools.NM
}

func (r *runtimeEnv) mergedCFlags(hostOS string, extra ...string) string {
	all, _ := r.visibilityFlags()
	r.flagsMu.RLock()
	all = append(all, r.globalCFlags...)
	r.flagsMu.RUnlock()
	all = append(all, extra...)
	return cmake.JoinFlags(hostOS, all)
}

func (r *runtimeEnv) mergedCxxFlags(hostOS string, extra ...string) string {
	_, all := r.visibilityFlags()
	r.flagsMu.RLock()
	all = append(all, r.globalCxxFlags...)
	r.flagsMu.RUnlock()
	all = append(all, extra...)
	return cmake.JoinFlags(hostOS, all)
}

func (r *runtimeEnv) mergedLdFlags(hostOS string, extra ...string) string {
	r.flagsMu.RLock()
	all := append(append([]string{}, r.globalLdFlags...), extra...)
	r.flagsMu.RUnlock()
	return cmake.JoinFlags(hostOS, all)
}

func (r *runtimeEnv) env() map[string]string {
	r.validateHostCToolchain("Env")
	tc := *r.tc
	for _, tool := range tc.Tools.Entries() {
		if *tool.Value == "" {
			continue
		}
		path, err := toolchain.ResolveToolPath(*tool.Value, tc.InstallPath)
		if err != nil {
			fatalScript(r.pkgName, "Env", "resolve %s %q: %v", tool.Name, *tool.Value, err)
		}
		*tool.Value = filepath.ToSlash(path)
	}
	if tc.Prefix != "" {
		if tc.InstallPath != "" && !filepath.IsAbs(tc.Prefix) {
			tc.Prefix = filepath.Join(tc.InstallPath, "bin", tc.Prefix)
		}
		tc.Prefix = filepath.ToSlash(tc.Prefix)
	}
	env := tc.Env()
	for key, value := range r.tc.CommandEnv() {
		env[key] = value
	}
	env["CFLAGS"] = strings.TrimSpace(r.cflags() + " " + r.mergedCFlags(runtime.GOOS))
	env["CXXFLAGS"] = strings.TrimSpace(r.cxxflags() + " " + r.mergedCxxFlags(runtime.GOOS))
	env["LDFLAGS"] = strings.TrimSpace(r.ldflags() + " " + r.mergedLdFlags(runtime.GOOS))
	if tc.Tools.STRIP != "" {
		env["STRIP"] = tc.Tools.STRIP
	}
	if tc.Tools.RANLIB != "" {
		env["RANLIB"] = tc.Tools.RANLIB
	}
	return env
}

func (r *runtimeEnv) makeTool() string {
	requireCompilerAccess(r.pkgName, "Make", r.compilerIndependent)
	if r.tc == nil || r.tc.Tools.MAKE == "" {
		return toolchain.MakeToolOf(r.tc)
	}
	path, err := toolchain.ResolveToolPath(r.tc.Tools.MAKE, r.tc.InstallPath)
	if err != nil {
		fatalScript(r.pkgName, "Make", "resolve %q: %v", r.tc.Tools.MAKE, err)
	}
	return path
}

func (r *runtimeEnv) shellEnv(forMake bool) map[string]string {
	if r.tc == nil {
		return nil
	}
	env := r.env()
	for _, key := range []string{"CC", "CXX", "AR", "LD", "STRIP", "RANLIB", "OBJCOPY", "SIZE", "OBJDUMP", "NM", "MAKE", "CROSS_COMPILE"} {
		if value := env[key]; value != "" {
			value = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "`", "\\`").Replace(value) + `"`
			if forMake {
				value = strings.ReplaceAll(value, "$", "$$")
			}
			env[key] = value
		}
	}
	return env
}

func (r *runtimeEnv) executionContext() context.Context {
	if r.buildContext != nil {
		return r.buildContext
	}
	return context.Background()
}

func (r *runtimeEnv) executionBudget() buildruntime.Budget {
	if r.buildRuntime != nil {
		return *r.buildRuntime
	}
	return buildruntime.Budget{Jobs: runtime.NumCPU()}
}

func (r *runtimeEnv) requireExecution(op string) {
	if r.draftCheck {
		fatalScript(r.pkgName, op, "cannot execute commands during a read-only configuration check; move the command into SetBuildFunc or a deferred generator")
	}
	if r.declaringBuild {
		fatalScript(r.pkgName, op, "cannot execute commands during OnBuild declaration; move the command into SetBuildFunc or a deferred generator")
	}
}

func (r *runtimeEnv) runMakeIn(dir string, args ...string) error {
	return r.runMakeInEnv(dir, nil, args...)
}

func (r *runtimeEnv) runMakeInEnv(dir string, extraEnv map[string]string, args ...string) error {
	r.requireExecution("Make")
	program := r.makeTool()
	ctx := r.executionContext()
	budget, release, err := r.executionBudget().ReserveHelper(ctx)
	if err != nil {
		return err
	}
	defer release()
	args, err = budget.MakeArgs(args, parallelEnvironment())
	if err != nil {
		return err
	}
	vlog.Info("  %s %s", program, strings.Join(args, " "))
	r.recordHelperStage()
	env := r.shellEnv(true)
	for key, value := range extraEnv {
		env[key] = value
	}
	return exec.RunWithEnvContext(ctx, dir, env, program, args...)
}

func (r *runtimeEnv) configure(pkg *Package, extraArgs ...string) error {
	r.requireExecution("Configure")
	r.toolchainFor("Configure")
	name, args := configureCommand(r.sourceDir(pkg))
	args = append(args, "--prefix="+filepath.ToSlash(r.dirs.InstallDir))
	if r.targetTriple() != "" {
		args = append(args, "--host="+r.targetTriple())
	}
	args = append(args, extraArgs...)
	return r.runEnv(r.shellEnv(false), name, args...)
}

func (r *runtimeEnv) make(args ...string) error {
	makeArgs := []string{"-C", filepath.ToSlash(r.dirs.BuildDir)}
	makeArgs = append(makeArgs, args...)
	return r.runMakeIn(r.dirs.BuildDir, makeArgs...)
}

func (r *runtimeEnv) run(name string, args ...string) {
	r.requireExecution("Run")
	vlog.Info("  %s %s", name, strings.Join(args, " "))
	if err := r.runIn(r.dirs.BuildDir, nil, name, args...); err != nil {
		fatalScript(r.pkgName, "Run", "%v", err)
	}
}

func (r *runtimeEnv) runInDir(dir, name string, args ...string) {
	r.requireExecution("RunIn")
	vlog.Info("  cd %s && %s %s", dir, name, strings.Join(args, " "))
	if err := r.runIn(dir, nil, name, args...); err != nil {
		fatalScript(r.pkgName, "RunIn", "%v", err)
	}
}

func (r *runtimeEnv) runEnv(env map[string]string, name string, args ...string) error {
	r.requireExecution("RunEnv")
	vlog.Info("  %s %s", name, strings.Join(args, " "))
	return r.runIn(r.dirs.BuildDir, env, name, args...)
}

func (r *runtimeEnv) runIn(dir string, extra map[string]string, name string, args ...string) error {
	ctx := r.executionContext()
	release, err := r.executionBudget().Reserve(ctx, 1)
	if err != nil {
		return err
	}
	defer release()
	env := make(map[string]string)
	if !r.compilerIndependent {
		env = r.tc.CommandEnv()
	}
	for key, value := range extra {
		if runtime.GOOS == "windows" && strings.EqualFold(key, "PATH") {
			key = "PATH"
		}
		env[key] = value
	}
	if r.tc != nil {
		for _, tool := range r.tc.Tools.Entries() {
			configured := *tool.Value
			if configured != "" && name == configured {
				r.toolchainFor("Run " + name)
				path, err := toolchain.ResolveToolPath(configured, r.tc.InstallPath)
				if err != nil {
					return err
				}
				name = path
				break
			}
		}
	}
	return exec.RunWithEnvContext(ctx, dir, env, name, args...)
}

func (r *runtimeEnv) ensureConfig(srcDir string) bool {
	r.requireExecution("EnsureConfig")
	requireCompilerAccess(r.pkgName, "EnsureConfig", r.compilerIndependent)
	if r.ensureConfigFn == nil {
		return false
	}
	generated, err := r.ensureConfigFn(srcDir, func(dir string, extraEnv map[string]string, args ...string) error {
		return r.runMakeInEnv(dir, extraEnv, args...)
	})
	if err != nil {
		fatalScript(r.pkgName, "EnsureConfig", "%v", err)
	}
	return generated
}

func (r *runtimeEnv) cmakeDir(dir string) string {
	if filepath.IsAbs(dir) {
		return dir
	}
	return r.buildPath(dir)
}

func (r *runtimeEnv) cmakeBuildDirPath() string {
	r.flagsMu.RLock()
	dir := r.cmakeBuildDir
	r.flagsMu.RUnlock()
	if dir == "" {
		return r.buildPath("cmake")
	}
	return r.cmakeDir(dir)
}

func (r *runtimeEnv) cmakeInstallDirPath() string {
	r.flagsMu.RLock()
	dir := r.cmakeInstallDir
	r.flagsMu.RUnlock()
	if dir != "" {
		return r.cmakeDir(dir)
	}
	if r.dirs.InstallDir != "" {
		return r.dirs.InstallDir
	}
	return r.buildPath("staging")
}

func (r *runtimeEnv) cmakeBuildType() string {
	r.flagsMu.RLock()
	config := r.cmakeConfig
	r.flagsMu.RUnlock()
	if config != "" {
		return config
	}
	return BuildAxesCMakeBuildType(ResolveBuildAxes(r.cfgVals))
}

func (r *runtimeEnv) cmakeGlobalFlagsArgs(hostOS string) []string {
	var args []string
	if cf := r.mergedCFlags(hostOS); cf != "" {
		args = append(args, "-DCMAKE_C_FLAGS="+cf)
	}
	if cxxf := r.mergedCxxFlags(hostOS); cxxf != "" {
		args = append(args, "-DCMAKE_CXX_FLAGS="+cxxf)
	}
	if ldf := r.mergedLdFlags(hostOS); ldf != "" {
		args = append(args,
			"-DCMAKE_EXE_LINKER_FLAGS="+ldf,
			"-DCMAKE_SHARED_LINKER_FLAGS="+ldf,
			"-DCMAKE_MODULE_LINKER_FLAGS="+ldf,
		)
	}
	return args
}

func (r *runtimeEnv) cmakeSettingsForHost(pkg *Package, hostOS string) cmake.Settings {
	return cmake.Settings{
		SourceDir:    r.sourceDir(pkg),
		BuildRoot:    r.dirs.BuildDir,
		BuildDir:     r.cmakeBuildDirPath(),
		InstallDir:   r.cmakeInstallDirPath(),
		BuildType:    r.cmakeBuildType(),
		HostOS:       hostOS,
		TargetOS:     r.targetOS(),
		TargetTriple: r.targetTriple(),
		Toolchain:    r.tc,
		GlobalFlags:  r.cmakeGlobalFlagsArgs(hostOS),
	}
}

func (r *runtimeEnv) cmakeConfigure(pkg *Package, extraArgs ...string) {
	r.requireExecution("CMakeConfigure")
	r.validateHostCToolchain("CMakeConfigure")
	r.cmakeMu.Lock()
	defer r.cmakeMu.Unlock()
	ctx := r.executionContext()
	release, err := r.executionBudget().Reserve(ctx, 1)
	if err != nil {
		fatalScript(r.pkgName, "CMakeConfigure", "%v", err)
	}
	defer release()
	engine := cmake.NewEngine(r.cmakeSettingsForHost(pkg, runtime.GOOS))
	plan, err := engine.PlanConfigure(extraArgs)
	if err != nil {
		fatalScript(r.pkgName, "CMakeConfigure", "%v", err)
	}
	if plan.Reuse {
		vlog.Info("  cmake configure (cached): %s", filepath.ToSlash(r.cmakeBuildDirPath()))
		return
	}
	if err := engine.Invalidate(); err != nil {
		vlog.Debug("  cmake configure: remove stale stamp: %v", err)
	}
	r.runCapturedCMake("CMakeConfigure", "configure", plan)
	if err := engine.Commit(plan); err != nil {
		vlog.Debug("  cmake configure: record fingerprint: %v", err)
	}
}

func (r *runtimeEnv) cmakeBuild(pkg *Package, extraArgs ...string) {
	r.requireExecution("CMakeBuild")
	r.toolchainFor("CMakeBuild")
	r.cmakeMu.Lock()
	defer r.cmakeMu.Unlock()
	ctx := r.executionContext()
	budget, release, err := r.executionBudget().ReserveHelper(ctx)
	if err != nil {
		fatalScript(r.pkgName, "CMakeBuild", "%v", err)
	}
	defer release()
	extra, err := budget.CMakeBuildArgs(extraArgs, parallelEnvironment())
	if err != nil {
		fatalScript(r.pkgName, "CMakeBuild", "%v", err)
	}
	plan, err := cmake.NewEngine(r.cmakeSettingsForHost(pkg, runtime.GOOS)).PlanBuild(extra)
	if err != nil {
		fatalScript(r.pkgName, "CMakeBuild", "%v", err)
	}
	r.runCapturedCMake("CMakeBuild", "build", plan)
}

func (r *runtimeEnv) cmakeInstall(pkg *Package, extraArgs ...string) {
	r.requireExecution("CMakeInstall")
	r.toolchainFor("CMakeInstall")
	r.cmakeMu.Lock()
	defer r.cmakeMu.Unlock()
	ctx := r.executionContext()
	release, err := r.executionBudget().Reserve(ctx, 1)
	if err != nil {
		fatalScript(r.pkgName, "CMakeInstall", "%v", err)
	}
	defer release()
	extra, err := r.executionBudget().CMakeInstallArgs(extraArgs, parallelEnvironment())
	if err != nil {
		fatalScript(r.pkgName, "CMakeInstall", "%v", err)
	}
	plan, err := cmake.NewEngine(r.cmakeSettingsForHost(pkg, runtime.GOOS)).PlanInstall(extra)
	if err != nil {
		fatalScript(r.pkgName, "CMakeInstall", "%v", err)
	}
	r.runCapturedCMake("CMakeInstall", "install", plan)
}

func (r *runtimeEnv) recordHelperStage() {
	if r.executedHelperStages != nil {
		r.executedHelperStages.Add(1)
	}
}

func (r *runtimeEnv) executedHelperStagesCount() int {
	if r.executedHelperStages == nil {
		return 0
	}
	return int(r.executedHelperStages.Load())
}

func (r *runtimeEnv) runCapturedCMake(op, phase string, plan cmake.Plan) {
	r.recordHelperStage()
	if err := os.MkdirAll(plan.Dir, 0755); err != nil {
		fatalScript(r.pkgName, op, "create cmake %s directory %q: %v", phase, plan.Dir, err)
	}
	output, err := r.runCMakeCaptured(phase, plan.Dir, plan.Executable, plan.Args)
	summary, detail := renderCMakeOutput(phase, output)
	if err != nil {
		printCMakeDetail(detail, vlog.IsQuiet())
		for _, line := range splitCMakeLines(output) {
			vlog.Verbose("%s", line)
		}
		fatalScript(r.pkgName, op, "%v", err)
	}
	vlog.Info("%s", summary)
	printCMakeDetail(detail, false)
	for _, line := range splitCMakeLines(output) {
		vlog.Verbose("%s", line)
	}
}

func (r *runtimeEnv) runCMakeCaptured(phase, dir, executable string, args []string) (string, error) {
	env := r.tc.CommandEnv()
	output, err := exec.RunWithOptions(executable, args, exec.RunOptions{
		Dir:              dir,
		Env:              env,
		Context:          r.executionContext(),
		Quiet:            true,
		ProgressInterval: cmakeHeartbeatInterval,
		OnProgress: func(elapsed time.Duration) {
			vlog.Error("  cmake %s: still running (%s)", phase, elapsed.Round(100*time.Millisecond))
		},
	})
	if err != nil {
		var commandErr *exec.CommandError
		if errors.As(err, &commandErr) {
			return commandErr.Output, err
		}
		return string(output), err
	}
	return string(output), nil
}
