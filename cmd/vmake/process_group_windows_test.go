//go:build windows

package main

import (
	"os/exec"
	"testing"
	"time"
)

func configureTestProcessGroup(*exec.Cmd) {}

func killTestProcessGroup(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}

func waitProcessesGone(*testing.T, []int, time.Duration) {}
