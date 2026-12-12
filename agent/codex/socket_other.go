//go:build !darwin && !linux

package agentcodex

import (
	"context"
	"errors"
	"net"
	"os/exec"
)

func prepareGroup(*exec.Cmd) error {
	return errors.New("codex: managed listeners require Linux or macOS")
}
func killGroup(int)                                  {}
func ownsSocket(context.Context, int, net.Conn) bool { return false }
