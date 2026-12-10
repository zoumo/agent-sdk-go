//go:build !linux && !darwin

package mock

import "golang.org/x/sys/unix"

func isAnonymousProgressPipe(_ uintptr, _ unix.Stat_t) (bool, error) {
	return false, nil
}
