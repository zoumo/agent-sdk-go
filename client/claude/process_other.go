//go:build !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly

// SPDX-License-Identifier: Apache-2.0
package claude

import (
	"errors"
	"os"
	"os/exec"
)

func prepareProcess(cmd *exec.Cmd)                     {}
func terminateProcess(cmd *exec.Cmd, force bool) error { return cmd.Process.Kill() }

func processAlreadyGone(err error) bool { return errors.Is(err, os.ErrProcessDone) }
