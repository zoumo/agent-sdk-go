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

func TestLaunchDaemonCleanupWaitsForLock(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	for _, mode := range []string{"delayed", "held", "replaced"} {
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
			cleanup := cleanupWhenUnlocked(target)
			require.NotNil(t, cleanup)
			done := make(chan struct{})
			go func() {
				defer close(done)
				cleanup()
			}()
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
				require.NoError(t, unix.Flock(int(holder.Fd()), unix.LOCK_UN))
			}
			select {
			case <-done:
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
