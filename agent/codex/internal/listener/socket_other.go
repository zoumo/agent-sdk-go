//go:build !darwin && !linux

package listener

import (
	"context"
	"errors"
	"net"
	"os/exec"
)

const SocketPathLimit = 0

func Publish(string, string) error {
	return errors.New("codex: managed listeners require Linux or macOS")
}

func PrepareGroup(*exec.Cmd) error {
	return errors.New("codex: managed listeners require Linux or macOS")
}
func KillGroup(int)                                  {}
func OwnsSocket(context.Context, int, net.Conn) bool { return false }
func DaemonCleanup(string) func() error              { return nil }
