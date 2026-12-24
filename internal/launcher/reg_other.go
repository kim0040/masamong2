//go:build !windows

package launcher

import "os/exec"

// reg is for Windows only; the callers in autostart.go are built on every system.
func reg(args ...string) *exec.Cmd { return exec.Command("reg", args...) }
