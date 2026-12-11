package mock

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func isAnonymousPipe(fd uintptr) (bool, error) {
	var stat unix.Stat_t
	if err := unix.Fstat(int(fd), &stat); err != nil {
		return false, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFIFO {
		return false, nil
	}
	return isAnonymousFIFO(fd, stat)
}

func validateBorrowedPipe(file *os.File, stream string) (bool, error) {
	raw, err := file.SyscallConn()
	if err != nil {
		return false, fmt.Errorf("inspect MockAgent %s: %w", stream, err)
	}
	var anonymous bool
	var flags int
	var inspectErr error
	controlErr := raw.Control(func(fd uintptr) {
		anonymous, inspectErr = isAnonymousPipe(fd)
		if inspectErr == nil && anonymous {
			flags, inspectErr = unix.FcntlInt(fd, unix.F_GETFL, 0)
		}
	})
	if err := errors.Join(controlErr, inspectErr); err != nil {
		return false, fmt.Errorf("inspect MockAgent %s: %w", stream, err)
	}
	if anonymous && flags&unix.O_NONBLOCK == 0 {
		return false, fmt.Errorf("MockAgent %s anonymous pipe must have O_NONBLOCK set by the caller", stream)
	}
	return anonymous, nil
}
