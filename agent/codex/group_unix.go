//go:build darwin || linux

package agentcodex

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

func prepareGroup(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return nil
}

func killGroup(pid int) {
	_ = unix.Kill(-pid, unix.SIGKILL)
}

func belongsToGroup(peer, leader int) bool {
	group, err := unix.Getpgid(peer)
	return peer > 0 && err == nil && group == leader
}
