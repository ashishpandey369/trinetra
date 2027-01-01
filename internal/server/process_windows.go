//go:build windows

package server

import (
	"os/exec"
	"syscall"
)

func configureCommand(cmd *exec.Cmd) {
	// Prevent a flashing console window when launching java.exe from MineHost on Windows.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow: true,
	}
}
