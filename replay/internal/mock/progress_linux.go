package mock

import "golang.org/x/sys/unix"

func isAnonymousProgressPipe(fd uintptr, _ unix.Stat_t) (bool, error) {
	var fs unix.Statfs_t
	err := unix.Fstatfs(int(fd), &fs)
	return fs.Type == unix.PIPEFS_MAGIC, err
}
