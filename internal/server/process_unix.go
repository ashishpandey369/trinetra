//go:build !windows

package server

import "os/exec"

func configureCommand(cmd *exec.Cmd) {
	// Keep standard Unix signal/pipe handling for clean stdin/stdout streaming.
	_ = cmd
}
