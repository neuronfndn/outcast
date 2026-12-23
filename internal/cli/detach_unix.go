//go:build unix

package cli

import (
	"os/exec"
	"syscall"
)

// detach lets cmd go on after the terminal is closed.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
