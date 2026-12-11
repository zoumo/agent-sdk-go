//go:build !linux && !darwin

package mock

import "golang.org/x/sys/unix"

func isAnonymousFIFO(_ uintptr, _ unix.Stat_t) (bool, error) {
	return false, nil
}
