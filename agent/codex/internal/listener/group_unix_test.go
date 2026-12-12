//go:build darwin || linux

package listener

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestLaunchDaemonCleanupRemovalFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can unlink files in a read-only directory")
	}
	t.Setenv("TMPDIR", "/tmp")
	for _, mode := range []string{"socket", "lock"} {
		t.Run(mode, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "daemon")
			socket, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", target)
			require.NoError(t, err)
			socket.(*net.UnixListener).SetUnlinkOnClose(false)
			require.NoError(t, socket.Close())
			lock, blocked := target+".lock", target
			if mode == "lock" {
				lock = filepath.Join(t.TempDir(), "daemon.lock")
				blocked = lock
			}
			require.NoError(t, os.WriteFile(lock, nil, 0o600))
			cleanup := cleanupWhenUnlocked(target, lock)
			require.NotNil(t, cleanup)
			dir := filepath.Dir(blocked)
			require.NoError(t, os.Chmod(dir, 0o500))
			defer func() { require.NoError(t, os.Chmod(dir, 0o700)) }()
			err = cleanup()
			require.ErrorIs(t, err, os.ErrPermission)
			var pathErr *os.PathError
			require.ErrorAs(t, err, &pathErr)
			require.Equal(t, blocked, pathErr.Path)
			require.FileExists(t, lock)
			if mode == "socket" {
				require.FileExists(t, target)
			} else {
				require.NoFileExists(t, target)
			}
		})
	}
}

func TestLaunchDaemonCleanupWaitsForLock(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	for _, mode := range []string{"delayed", "held", "replaced", "replaced-lock"} {
		t.Run(mode, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "daemon")
			socket, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", target)
			require.NoError(t, err)
			socket.(*net.UnixListener).SetUnlinkOnClose(false)
			require.NoError(t, socket.Close())
			lock := target + ".lock"
			holder, err := os.Create(lock)
			require.NoError(t, err)
			defer holder.Close()
			require.NoError(t, unix.Flock(int(holder.Fd()), unix.LOCK_EX))
			cleanup := cleanupWhenUnlocked(target, lock)
			require.NotNil(t, cleanup)
			done := make(chan error, 1)
			go func() { done <- cleanup() }()
			if mode != "held" {
				select {
				case <-done:
					t.Fatal("cleanup returned before lock release")
				case <-time.After(50 * time.Millisecond):
				}
				if mode == "replaced" {
					require.NoError(t, os.Remove(target))
					require.NoError(t, os.WriteFile(target, []byte("replacement"), 0o600))
				}
				if mode == "replaced-lock" {
					require.NoError(t, os.Remove(lock))
					require.NoError(t, os.WriteFile(lock, nil, 0o600))
				}
				require.NoError(t, unix.Flock(int(holder.Fd()), unix.LOCK_UN))
			}
			select {
			case err := <-done:
				require.NoError(t, err)
			case <-time.After(2 * time.Second):
				t.Fatal("cleanup blocked indefinitely")
			}
			if mode == "delayed" {
				require.NoFileExists(t, target)
				require.NoFileExists(t, lock)
			} else {
				require.FileExists(t, target)
				require.FileExists(t, lock)
			}
		})
	}
}
