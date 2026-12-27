package api

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/spock2300/vmake/internal/buildruntime"
	cmake "github.com/spock2300/vmake/internal/cmake"
	"github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/internal/scriptwatch"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type runtimeEnv struct {
	initialized    bool
	draftCheck     bool
	declaringBuild bool
	BindPhaseState
	executedHelperStages *int
	cfgVals              map[string]any
	cmakeBuildDir        string
	stagingDir           string
	cmakeConfig          string
}

func newRuntimeEnv(pkgName string, cfgVals map[string]any) runtimeEnv {
	return runtimeEnv{
		initialized:          true,
		BindPhaseState:       BindPhaseState{pkgName: pkgName},
		executedHelperStages: new(int),
		cfgVals:              cfgVals,
	}
}

func (r *runtimeEnv) addHelperStage() {
	if r.executedHelperStages == nil {
		r.executedHelperStages = new(int)
	}
	*r.executedHelperStages++
}

func (r *runtimeEnv) helperStageCount() int {
	if r.executedHelperStages == nil {
		return 0
	}
	return *r.executedHelperStages
}

func (r *runtimeEnv) targetOS() string {
	return r.platform.OSOrHost()
}

func (r *runtimeEnv) targetTriple() string {
	return r.platform.Triple
}

func (r *runtimeEnv) sourceDir(pkg *Package) string {
	if r.explicitSourceDir != "" {
		return r.explicitSourceDir
	}
	if r.dirs.RecipeDir != "" {
		return r.dirs.RecipeDir
	}
	if pkg != nil {
		return pkg.RecipeDir()
	}
	return ""
}

func (r *runtimeEnv) recipeDir(pkg *Package) string {
	if r.dirs.RecipeDir != "" {
		return r.dirs.RecipeDir
	}
	if pkg != nil {
		return pkg.RecipeDir()
	}
	return ""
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

func (r *runtimeEnv) validateHostCToolchain(op string) *toolchain.Toolchain {
	tc := r.toolchainFor(op)
	if r.hostPackage {
		if errs := toolchain.ValidateToolchain(tc); len(errs) > 0 {
			fatalScript(r.pkgName, op, "host package %s requires a valid host C/C++ toolchain (%s): %v", r.pkgName, tc.Name, errs[0])
		}
	}
	return tc
}

func (r *runtimeEnv) cflags() string {
	return strings.Join(DefaultBuildFlags(r.toolchainFor("CFlags").Name, r.targetOS()).CFlags, " ")
}

func (r *runtimeEnv) cxxflags() string {
	return strings.Join(DefaultBuildFlags(r.toolchainFor("CXXFlags").Name, r.targetOS()).CxxFlags, " ")
}

func (r *runtimeEnv) ldflags() string {
	return strings.Join(DefaultBuildFlags(r.toolchainFor("LDFlags").Name, r.targetOS()).LdFlags, " ")
}

func (r *runtimeEnv) mergedCFlags(hostOS string, extra ...string) string {
	vis, _ := BindVisibilityFlags(r.defaultVisibilityHidden)
	return cmake.JoinFlags(hostOS, slices.Concat(vis, r.globalCFlags, extra))
}

func (r *runtimeEnv) mergedCxxFlags(hostOS string, extra ...string) string {
	_, vis := BindVisibilityFlags(r.defaultVisibilityHidden)
	return cmake.JoinFlags(hostOS, slices.Concat(vis, r.globalCxxFlags, extra))
}

func (r *runtimeEnv) mergedLdFlags(hostOS string, extra ...string) string {
	return cmake.JoinFlags(hostOS, slices.Concat(r.globalLdFlags, extra))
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
	base := r.buildContext
	if base == nil {
		base = context.Background()
	}
	watch := scriptwatch.Context()
	if watch.Done() == nil {
		return base
	}
	ctx, cancel := context.WithCancel(base)
	context.AfterFunc(watch, cancel)
	return ctx
}

func (r *runtimeEnv) executionBudget() buildruntime.Budget {
	if r.buildRuntime != nil {
		return *r.buildRuntime
	}
	return buildruntime.Budget{Jobs: runtime.NumCPU()}
}

func (r *runtimeEnv) requireInitialized(op string) {
	if !r.initialized {
		fatalScript(r.pkgName, op, "context is not initialized; host operations are unavailable during read-only inspection")
	}
}

func (r *runtimeEnv) requireExecution(op string) {
	r.requireInitialized(op)
	if r.readOnlyScripts {
		fatalScript(r.pkgName, op, "cannot execute host commands during read-only inspection; move the command into SetBuildFunc or a deferred generator")
	}
	if r.draftCheck {
		fatalScript(r.pkgName, op, "cannot execute commands during a read-only inspection (configuration check); move the command into SetBuildFunc or a deferred generator")
	}
	if r.declaringBuild {
		fatalScript(r.pkgName, op, "cannot execute commands during OnBuild declaration or read-only inspection; move the command into SetBuildFunc or a deferred generator")
	}
}

func (r *runtimeEnv) runMakeInEnv(dir string, extraEnv map[string]string, args ...string) error {
	r.requireExecution("Make")
	program := r.makeTool()
	args, err := r.executionBudget().MakeArgs(args, parallelEnvironment())
	if err != nil {
		return err
	}
	vlog.Info("  %s %s", program, strings.Join(args, " "))
	r.addHelperStage()
	env := r.shellEnv(true)
	for key, value := range extraEnv {
		env[key] = value
	}
	return exec.RunWithEnvContext(r.executionContext(), dir, env, program, args...)
}

func (r *runtimeEnv) make(args ...string) error {
	makeArgs := append([]string{"-C", filepath.ToSlash(r.dirs.BuildDir)}, args...)
	return r.runMakeInEnv(r.dirs.BuildDir, nil, makeArgs...)
}

func (r *runtimeEnv) run(name string, args ...string) {
	r.requireExecution("Run")
	vlog.Info("  %s %s", name, strings.Join(args, " "))
	if err := r.runIn(r.dirs.BuildDir, nil, name, args...); err != nil {
		fatalScript(r.pkgName, "Run", "%v", err)
	}
}

func (r *runtimeEnv) prepareCommandExec(op, dir string, extra map[string]string, name string) (map[string]string, string, error) {
	env := make(map[string]string)
	if !r.compilerIndependent && r.tc != nil {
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
				r.toolchainFor(op + " " + name)
				path, err := toolchain.ResolveToolPath(configured, r.tc.InstallPath)
				if err != nil {
					return nil, "", err
				}
				name = path
				break
			}
		}
	}
	return env, name, nil
}

func (r *runtimeEnv) runIn(dir string, extra map[string]string, name string, args ...string) error {
	env, resolvedName, err := r.prepareCommandExec("Run", dir, extra, name)
	if err != nil {
		return err
	}
	return exec.RunWithEnvContext(r.executionContext(), dir, env, resolvedName, args...)
}

func (r *runtimeEnv) outputIn(dir string, extra map[string]string, name string, args ...string) (string, error) {
	env, resolvedName, err := r.prepareCommandExec("Output", dir, extra, name)
	if err != nil {
		return "", err
	}
	return exec.RunStdoutWithEnvContext(r.executionContext(), dir, env, resolvedName, args...)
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
	if r.cmakeBuildDir == "" {
		return r.buildPath("cmake")
	}
	return r.cmakeDir(r.cmakeBuildDir)
}

func (r *runtimeEnv) stagingDirPath() string {
	if r.stagingDir != "" {
		return r.cmakeDir(r.stagingDir)
	}
	if r.dirs.StagingDir != "" {
		return r.dirs.StagingDir
	}
	return r.buildPath("staging")
}

func (r *runtimeEnv) stagingPath(elem ...string) string {
	return joinRequiredBasePath(r.pkgName, "StagingPath", "staging directory is not available", r.stagingDirPath(), elem...)
}

func (r *runtimeEnv) cmakeBuildType() string {
	if r.cmakeConfig != "" {
		return r.cmakeConfig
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
		StagingDir:   r.stagingDirPath(),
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

func (r *runtimeEnv) runCMakeStage(pkg *Package, install bool, extraArgs ...string) {
	op, phase := "CMakeBuild", "build"
	if install {
		op, phase = "CMakeInstall", "install"
	}
	r.requireExecution(op)
	r.toolchainFor(op)
	var (
		extra []string
		plan  cmake.Plan
		err   error
	)
	if install {
		extra, err = r.executionBudget().CMakeInstallArgs(extraArgs, parallelEnvironment())
	} else {
		extra, err = r.executionBudget().CMakeBuildArgs(extraArgs, parallelEnvironment())
	}
	if err != nil {
		fatalScript(r.pkgName, op, "%v", err)
	}
	engine := cmake.NewEngine(r.cmakeSettingsForHost(pkg, runtime.GOOS))
	if install {
		plan, err = engine.PlanInstall(extra)
	} else {
		plan, err = engine.PlanBuild(extra)
	}
	if err != nil {
		fatalScript(r.pkgName, op, "%v", err)
	}
	r.runCapturedCMake(op, phase, plan)
}

func (r *runtimeEnv) runCapturedCMake(op, phase string, plan cmake.Plan) {
	r.addHelperStage()
	if err := os.MkdirAll(plan.Dir, 0755); err != nil {
		fatalScript(r.pkgName, op, "create cmake %s directory %q: %v", phase, plan.Dir, err)
	}
	output, err := r.runCMakeCaptured(phase, plan.Dir, plan.Executable, plan.Args)
	summary, detail := renderCMakeOutput(phase, output)
	logVerbose := func() {
		for _, line := range splitCMakeLines(output) {
			vlog.Verbose("%s", line)
		}
	}
	if err != nil {
		printCMakeDetail(detail, vlog.IsQuiet())
		logVerbose()
		fatalScript(r.pkgName, op, "%v", err)
	}
	vlog.Info("%s", summary)
	printCMakeDetail(detail, false)
	logVerbose()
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
