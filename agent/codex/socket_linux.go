package agentcodex

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func procEndpoint(addr *net.TCPAddr) string {
	ip := addr.IP.To16()
	if ipv4 := addr.IP.To4(); ipv4 != nil {
		ip = ipv4
	}
	var result strings.Builder
	for len(ip) > 0 {
		fmt.Fprintf(&result, "%08X", binary.NativeEndian.Uint32(ip))
		ip = ip[4:]
	}
	fmt.Fprintf(&result, ":%04X", addr.Port)
	return result.String()
}

func ownsSocket(ctx context.Context, pid int, conn net.Conn) bool {
	if socket, ok := conn.(*net.UnixConn); ok {
		raw, err := socket.SyscallConn()
		if err != nil {
			return false
		}
		var peer *unix.Ucred
		err = raw.Control(func(fd uintptr) { peer, _ = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) })
		return err == nil && peer != nil && belongsToGroup(int(peer.Pid), pid)
	}
	server := conn.RemoteAddr().(*net.TCPAddr)
	path := "/proc/" + strconv.Itoa(pid) + "/"
	table := path + "net/tcp"
	if server.IP.To4() == nil {
		table += "6"
	}
	local, remote := procEndpoint(server), procEndpoint(conn.LocalAddr().(*net.TCPAddr))
	for {
		data, err := os.ReadFile(table)
		if err != nil {
			return false
		}
		for line := range strings.SplitSeq(string(data), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 10 || fields[1] != local || fields[2] != remote || fields[3] != "01" || fields[9] == "0" {
				continue
			}
			processes, readErr := os.ReadDir("/proc")
			if readErr != nil {
				return false
			}
			for _, process := range processes {
				peer, parseErr := strconv.Atoi(process.Name())
				if parseErr != nil || !belongsToGroup(peer, pid) {
					continue
				}
				descriptors := "/proc/" + process.Name() + "/fd/"
				files, _ := os.ReadDir(descriptors)
				for _, file := range files {
					link, _ := os.Readlink(descriptors + file.Name())
					if link == "socket:["+fields[9]+"]" {
						return true
					}
				}
			}
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(20 * time.Millisecond):
		}
	}
}
