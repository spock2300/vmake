package api

import (
	"path/filepath"
	"runtime"
	"strings"

	cmake "github.com/spock2300/vmake/internal/cmake"
	"github.com/spock2300/vmake/internal/exec"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func (p *Package) MergedCFlags(extra ...string) string {
	return p.mergedCFlags(runtime.GOOS, extra...)
}

func (p *Package) mergedCFlags(hostOS string, extra ...string) string {
	all, _ := p.VisibilityFlags()
	all = append(all, p.globalCFlags...)
	all = append(all, extra...)
	return cmake.JoinFlags(hostOS, all)
}

func (p *Package) MergedCxxFlags(extra ...string) string {
	return p.mergedCxxFlags(runtime.GOOS, extra...)
}

func (p *Package) mergedCxxFlags(hostOS string, extra ...string) string {
	_, all := p.VisibilityFlags()
	all = append(all, p.globalCxxFlags...)
	all = append(all, extra...)
	return cmake.JoinFlags(hostOS, all)
}

func (p *Package) MergedLdFlags(extra ...string) string {
	return p.mergedLdFlags(runtime.GOOS, extra...)
}

func (p *Package) mergedLdFlags(hostOS string, extra ...string) string {
	all := append(append([]string{}, p.globalLdFlags...), extra...)
	return cmake.JoinFlags(hostOS, all)
}

func (p *Package) Env() map[string]string {
	p.validateHostCToolchain("Env")
	tc := *p.tc
	for _, tool := range tc.Tools.Entries() {
		if *tool.Value == "" {
			continue
		}
		path, err := toolchain.ResolveToolPath(*tool.Value, tc.InstallPath)
		if err != nil {
			fatalScript(p.name, "Env", "resolve %s %q: %v", tool.Name, *tool.Value, err)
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
	for key, value := range p.tc.CommandEnv() {
		env[key] = value
	}
	env["CFLAGS"] = strings.TrimSpace(p.CFlags() + " " + p.MergedCFlags())
	env["CXXFLAGS"] = strings.TrimSpace(p.CXXFlags() + " " + p.MergedCxxFlags())
	env["LDFLAGS"] = strings.TrimSpace(p.LDFlags() + " " + p.MergedLdFlags())
	if tc.Tools.STRIP != "" {
		env["STRIP"] = tc.Tools.STRIP
	}
	if tc.Tools.RANLIB != "" {
		env["RANLIB"] = tc.Tools.RANLIB
	}
	return env
}

func (p *Package) makeTool() string {
	if p.tc == nil || p.tc.Tools.MAKE == "" {
		return toolchain.MakeToolOf(p.tc)
	}
	path, err := toolchain.ResolveToolPath(p.tc.Tools.MAKE, p.tc.InstallPath)
	if err != nil {
		fatalScript(p.name, "Make", "resolve %q: %v", p.tc.Tools.MAKE, err)
	}
	return path
}

func (p *Package) shellEnv(forMake bool) map[string]string {
	if p.tc == nil {
		return nil
	}
	env := p.Env()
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

func (p *Package) runMakeIn(dir string, args ...string) error {
	return p.runMakeInEnv(dir, nil, args...)
}

func (p *Package) runMakeInEnv(dir string, extraEnv map[string]string, args ...string) error {
	program := p.makeTool()
	args, err := p.executionBudget().MakeArgs(args, parallelEnvironment())
	if err != nil {
		return err
	}
	if p.logAndDryRun(program, args) {
		return nil
	}
	p.executedHelperStages++
	env := p.shellEnv(true)
	for key, value := range extraEnv {
		env[key] = value
	}
	return exec.RunWithEnvContext(p.executionContext(), dir, env, program, args...)
}

func (p *Package) Configure(extraArgs ...string) error {
	name, args := configureCommand(p.SrcDir())
	// Slash-separated prefix: it is an sh argv element, and the MSYS runtime
	// de-quotes backslashes there.
	args = append(args, "--prefix="+filepath.ToSlash(p.dirs.InstallDir))
	if p.TargetTriple() != "" {
		args = append(args, "--host="+p.TargetTriple())
	}
	args = append(args, extraArgs...)
	return p.RunEnv(p.shellEnv(false), name, args...)
}

func (p *Package) Make(args ...string) error {
	// Slash-separated -C path: MSYS make de-quotes backslashes in argv, and
	// forward slashes work for native make implementations too.
	makeArgs := []string{"-C", filepath.ToSlash(p.dirs.BuildDir)}
	makeArgs = append(makeArgs, args...)
	return p.runMakeIn(p.dirs.BuildDir, makeArgs...)
}

func (p *Package) logAndDryRun(name string, args []string) bool {
	vlog.Info("  %s %s", name, strings.Join(args, " "))
	return p.dryRun
}

func (p *Package) Run(name string, args ...string) {
	if p.logAndDryRun(name, args) {
		return
	}
	if err := p.runIn(p.dirs.BuildDir, nil, name, args...); err != nil {
		fatalScript(p.name, "Run", "%v", err)
	}
}

func (p *Package) RunIn(dir, name string, args ...string) {
	vlog.Info("  cd %s && %s %s", dir, name, strings.Join(args, " "))
	if p.dryRun {
		return
	}
	if err := p.runIn(dir, nil, name, args...); err != nil {
		fatalScript(p.name, "RunIn", "%v", err)
	}
}

func (p *Package) RunEnv(env map[string]string, name string, args ...string) error {
	if p.logAndDryRun(name, args) {
		return nil
	}
	return p.runIn(p.dirs.BuildDir, env, name, args...)
}

func (p *Package) runIn(dir string, extra map[string]string, name string, args ...string) error {
	env := p.tc.CommandEnv()
	for key, value := range extra {
		if runtime.GOOS == "windows" && strings.EqualFold(key, "PATH") {
			key = "PATH"
		}
		env[key] = value
	}
	if p.tc != nil {
		for _, tool := range p.tc.Tools.Entries() {
			configured := *tool.Value
			if configured != "" && name == configured {
				path, err := toolchain.ResolveToolPath(configured, p.tc.InstallPath)
				if err != nil {
					return err
				}
				name = path
				break
			}
		}
	}
	return exec.RunWithEnvContext(p.executionContext(), dir, env, name, args...)
}
