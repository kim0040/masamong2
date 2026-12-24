package launcher

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

// reg runs the registry program without a console window. The service has none itself, so Windows would open one on
// the desktop for a moment, each time the console asks whether Masamong starts at login.
func reg(args ...string) *exec.Cmd {
	cmd := exec.Command("reg", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	return cmd
}
