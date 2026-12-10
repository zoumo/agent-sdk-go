package testutil

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// ProgressPipe creates the notification reader and a writer whose inherited
// mode remains nonblocking when os/exec calls File.Fd.
func ProgressPipe(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	reader, original, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = reader.Close() })
	defer original.Close()

	fd, err := unix.FcntlInt(original.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	require.NoError(t, err)
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		t.Fatal(err)
	}
	writer := os.NewFile(uintptr(fd), "replay-progress")
	t.Cleanup(func() { _ = writer.Close() })
	return reader, writer
}
