package agentcodex

import (
	"bytes"
	"context"
	"net"
	"os/exec"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

func ownsSocket(ctx context.Context, pid int, conn net.Conn) bool {
	if socket, ok := conn.(*net.UnixConn); ok {
		raw, err := socket.SyscallConn()
		if err != nil {
			return false
		}
		var peer int
		err = raw.Control(func(fd uintptr) { peer, _ = unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID) })
		return err == nil && belongsToGroup(peer, pid)
	}
	expected := []byte("\nn" + conn.RemoteAddr().String() + "->" + conn.LocalAddr().String() + "\n")
	for {
		list, err := exec.CommandContext(ctx, "/usr/sbin/lsof", "-nP", "-a", "-g", strconv.Itoa(pid), "-iTCP", "-Fn").Output()
		if err == nil && bytes.Contains(list, expected) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(20 * time.Millisecond):
		}
	}
}
