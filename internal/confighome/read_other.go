//go:build !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly

package confighome

import "os"

func openRead(root *os.Root, name string) (*os.File, error) {
	return root.Open(name)
}
