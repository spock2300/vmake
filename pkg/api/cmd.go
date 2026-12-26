package api

import (
	"maps"
	"strings"

	vlog "github.com/spock2300/vmake/pkg/log"
)

type Cmd struct {
	env   *runtimeEnv
	name  string
	args  []string
	dir   string
	extra map[string]string
}

func newCmd(env *runtimeEnv, name string, args ...string) *Cmd {
	var baseDir string
	if env != nil {
		baseDir = env.dirs.BuildDir
	}
	return &Cmd{
		env:  env,
		name: name,
		args: append([]string(nil), args...),
		dir:  baseDir,
	}
}

func (c *Cmd) requireEnv(op string) *runtimeEnv {
	if c == nil || c.env == nil {
		var zero runtimeEnv
		zero.requireExecution(op)
		return &zero
	}
	c.env.requireExecution(op)
	return c.env
}

func (c *Cmd) Dir(dir string) *Cmd {
	if c == nil || c.env == nil {
		var zero runtimeEnv
		zero.requireInitialized("Dir")
		return nil
	}
	c.env.requireInitialized("Dir")
	if strings.TrimSpace(dir) == "" {
		fatalScript(c.env.pkgName, "Dir", "command working directory must not be empty")
	}
	c.dir = dir
	return c
}

func (c *Cmd) Env(extra map[string]string) *Cmd {
	if c == nil || c.env == nil {
		var zero runtimeEnv
		zero.requireInitialized("Env")
		return nil
	}
	c.env.requireInitialized("Env")
	if len(extra) == 0 {
		return c
	}
	if c.extra == nil {
		c.extra = make(map[string]string, len(extra))
	}
	maps.Copy(c.extra, extra)
	return c
}

func (c *Cmd) execRun(op string) error {
	env := c.requireEnv(op)
	dir := c.dir
	if dir == "" {
		dir = env.dirs.BuildDir
	}
	if dir != env.dirs.BuildDir && dir != "" {
		vlog.Info("  cd %s && %s %s", dir, c.name, strings.Join(c.args, " "))
	} else {
		vlog.Info("  %s %s", c.name, strings.Join(c.args, " "))
	}
	return env.runIn(dir, c.extra, c.name, c.args...)
}

func (c *Cmd) execOutput(op string) (string, error) {
	env := c.requireEnv(op)
	dir := c.dir
	if dir == "" {
		dir = env.dirs.BuildDir
	}
	return env.outputIn(dir, c.extra, c.name, c.args...)
}

func (c *Cmd) Run() {
	if err := c.execRun("Run"); err != nil {
		fatalScript(c.env.pkgName, "Run", "%v", err)
	}
}

func (c *Cmd) TryRun() error {
	return c.execRun("TryRun")
}

func (c *Cmd) Output() string {
	out, err := c.execOutput("Output")
	if err != nil {
		fatalScript(c.env.pkgName, "Output", "%v", err)
	}
	return out
}

func (c *Cmd) TryOutput() (string, error) {
	return c.execOutput("TryOutput")
}
