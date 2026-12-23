package cli

import (
	"os/exec"
	"syscall"
)

// detach lets cmd go on without a window after the terminal is closed.
func detach(cmd *exec.Cmd) {
	const newGroup, noWindow = 0x200, 0x08000000
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: newGroup | noWindow}
}
