//go:build linux

package main

import (
	"os"
	"os/exec"
	"syscall"
)

// startAgentDetached launches the agent in its own session so it survives the
// panel command exiting.
func startAgentDetached(configPath string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "agent", "-config", configPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
