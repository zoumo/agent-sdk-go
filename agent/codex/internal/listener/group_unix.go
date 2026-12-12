//go:build darwin || linux

package listener

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const SocketPathLimit = len(unix.RawSockaddrUnix{}.Path)

func Publish(private, public string) error {
	return unix.Linkat(unix.AT_FDCWD, private, unix.AT_FDCWD, public, 0)
}

func PrepareGroup(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return nil
}

func KillGroup(pid int) {
	_ = unix.Kill(-pid, unix.SIGKILL)
}

func belongsToGroup(peer, leader int) bool {
	group, err := unix.Getpgid(peer)
	return peer > 0 && err == nil && group == leader
}

func DaemonCleanup(private string) func() {
	target, err := os.Readlink(private)
	if err != nil {
		return nil
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(private))
	if err != nil {
		return nil
	}
	tmp, err := filepath.EvalSymlinks("/tmp")
	if err != nil {
		return nil
	}
	key := sha256.Sum256([]byte(filepath.Join(dir, filepath.Base(private))))
	if target != filepath.Join(tmp, fmt.Sprintf("codex-daemon-%d/%x", os.Getuid(), key)) {
		return nil
	}
	return cleanupWhenUnlocked(target)
}

func cleanupWhenUnlocked(target string) func() {
	socket, err := os.Lstat(target)
	if err != nil || socket.Mode()&os.ModeSocket == 0 {
		return nil
	}
	lock := target + ".lock"
	info, err := os.Lstat(lock)
	if err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
		return nil
	}
	return func() {
		handle, err := os.Open(lock)
		if err != nil {
			return
		}
		defer handle.Close()
		if current, err := handle.Stat(); err != nil || !os.SameFile(info, current) {
			return
		}
		deadline := time.Now().Add(500 * time.Millisecond)
		for {
			err := unix.Flock(int(handle.Fd()), unix.LOCK_EX|unix.LOCK_NB)
			if err == nil {
				break
			}
			if !errors.Is(err, unix.EWOULDBLOCK) || time.Now().After(deadline) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		if current, err := os.Lstat(target); err != nil || current.Mode()&os.ModeSocket == 0 || !os.SameFile(socket, current) {
			return
		}
		if current, err := os.Lstat(lock); err == nil && os.SameFile(info, current) && os.Remove(target) == nil {
			_ = os.Remove(lock)
		}
	}
}
