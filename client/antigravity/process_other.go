//go:build !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly

package antigravity

import "os/exec"

func prepareProcess(_ *exec.Cmd) {}

func killProcess(cmd *exec.Cmd) error {
	return cmd.Process.Kill()
}
