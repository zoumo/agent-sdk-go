package mock

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

func validateProgress(notification *os.File) (bool, error) {
	if notification == nil {
		return false, nil
	}
	// os.NewFile preserves the inherited mode, so Fd does not reset it.
	fd := notification.Fd()
	var stat unix.Stat_t
	if err := unix.Fstat(int(fd), &stat); err != nil {
		return false, fmt.Errorf("inspect --progress-fd: %w", err)
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFIFO {
		return false, nil
	}
	anonymous, err := isAnonymousProgressPipe(fd, stat)
	if err != nil {
		return false, fmt.Errorf("inspect --progress-fd pipe: %w", err)
	}
	if !anonymous {
		return false, nil
	}
	flags, err := unix.FcntlInt(fd, unix.F_GETFL, 0)
	if err != nil {
		return false, fmt.Errorf("read --progress-fd flags: %w", err)
	}
	if flags&unix.O_NONBLOCK == 0 {
		return false, errors.New("--progress-fd anonymous pipe write end must have O_NONBLOCK set by the caller")
	}
	// An already nonblocking file can still fail registration with Go's poller.
	if err := notification.SetWriteDeadline(time.Time{}); err != nil {
		return false, fmt.Errorf("--progress-fd anonymous pipe must support write deadlines: %w", err)
	}
	return true, nil
}

func writeProgress(ctx context.Context, notification *os.File, cancellable bool, marker []byte) error {
	if !cancellable {
		_, err := notification.Write(marker)
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Interrupt a pending write through the poller. The deadline belongs to
	// our os.File, while the status flags are shared with the caller.
	stop := context.AfterFunc(ctx, func() {
		_ = notification.SetWriteDeadline(time.Now())
	})
	defer stop()
	_, err := notification.Write(marker)
	if errors.Is(err, os.ErrDeadlineExceeded) && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
