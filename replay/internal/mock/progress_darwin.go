package mock

import "golang.org/x/sys/unix"

func isAnonymousProgressPipe(_ uintptr, stat unix.Stat_t) (bool, error) {
	// XNU pipe_stat leaves st_dev zero. Named FIFOs are filesystem vnodes.
	return stat.Dev == 0, nil
}
