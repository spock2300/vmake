package gitusr

import (
	"os/exec"

	"github.com/spock2300/vmake/internal/gitcmd"
)

func gitExecPathOutput() ([]byte, error) {
	cmd := exec.Command("git", gitcmd.Args("--exec-path")...)
	cmd.Env = gitcmd.NonInteractiveEnv(cmd.Environ())
	return cmd.Output()
}
