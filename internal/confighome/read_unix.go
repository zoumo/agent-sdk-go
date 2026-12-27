//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package confighome

import (
	"os"
	"syscall"
)

func openRead(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
}
