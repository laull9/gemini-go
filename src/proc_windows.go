//go:build windows

package main

import (
	"os/exec"
	"strconv"
	"syscall"
)

func newShellCommand(command string) *exec.Cmd {
	if pwsh, err := exec.LookPath("pwsh"); err == nil {
		cmd := exec.Command(pwsh, "-NoProfile", "-NonInteractive", "-Command", command)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		return cmd
	}
	if ps, err := exec.LookPath("powershell.exe"); err == nil {
		cmd := exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command", command)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		return cmd
	}
	cmd := exec.Command("cmd.exe", "/C", command)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd
}

func killProcessTree(pid int) {
	if pid <= 0 {
		return
	}
	kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	kill.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = kill.Run()
}
