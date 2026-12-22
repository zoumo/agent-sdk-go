package lifecycle

import (
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

func TestStoppedLaunchAcceptsConfirmedExitWithoutRecheckingPID(t *testing.T) {
	group := syscall.Getpgrp()
	process := tool.Object{"pid": group}

	process["state"] = "started"
	require.ErrorIs(t, stoppedLaunch(process), ErrBusy)

	process["state"] = "stopped"
	require.NoError(t, stoppedLaunch(process))
}

func TestStoppedVersionProbeRejectsUnresolvedLaunchEvidence(t *testing.T) {
	for _, testCase := range []struct {
		name    string
		process tool.Object
		valid   bool
	}{
		{name: "not started", process: tool.Object{"state": "not-started", "pid": 0}, valid: true},
		{name: "stopped", process: tool.Object{"state": "stopped", "pid": 123}, valid: true},
		{name: "stopped without identity", process: tool.Object{"state": "stopped", "pid": 0}},
		{name: "launching", process: tool.Object{"state": "launching", "pid": 0}},
		{name: "still running", process: tool.Object{"state": "started", "pid": syscall.Getpgrp()}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "probe.json")
			require.NoError(t, tool.WriteJSON(path, testCase.process))
			err := requireStoppedVersionProbe(path)
			if testCase.valid {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}
