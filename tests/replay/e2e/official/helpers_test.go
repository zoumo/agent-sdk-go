package official

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

// Cancellation is triggered at the observed protocol boundary. The existing
// process watchdog remains 45s; native startup cost cannot cancel the wrong phase.
func cancelOfficialDuringProtocol(t *testing.T, env []string, fixture string, args ...string) conformance.CommandResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Getenv("AGENT_REPLAY_BIN"), args...)
	cmd.Env, cmd.Dir = env, t.TempDir()
	cmd.WaitDelay = 5 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	ready := false
	for !ready {
		var active conformance.Object
		if conformance.ReadJSONFile(filepath.Join(fixture, "official.json"), &active) == nil {
			var checkpoint conformance.Object
			ready = conformance.ReadJSONFile(filepath.Join(fixture, filepath.FromSlash(conformance.Str(active["staging"])), "checkpoint.json"), &checkpoint) == nil
		}
		if ready {
			break
		}
		select {
		case err := <-done:
			require.NoError(t, err, stderr.String())
			t.Fatal("driver exited before protocol cancellation boundary")
		case <-ctx.Done():
			t.Fatal("protocol cancellation boundary was not reached")
		case <-time.After(10 * time.Millisecond):
		}
	}
	require.NoError(t, cmd.Process.Signal(syscall.SIGTERM))
	err := <-done
	require.Error(t, err, stderr.String())
	return conformance.CommandResult{Stdout: stdout.String(), Stderr: stderr.String(), Code: cmd.ProcessState.ExitCode()}
}

func officialRunResult(t *testing.T, fixtureDir string) conformance.Object {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(fixtureDir, "packages", "*", "record", "*", "result.json"))
	require.NoError(t, err)
	failures, err := filepath.Glob(filepath.Join(fixtureDir, "failures", "official-record", "*", "result.json"))
	require.NoError(t, err)
	paths = conformance.OwnOfficialEvidence(t, fixtureDir, append(paths, failures...))
	require.Len(t, paths, 1)
	return conformance.ReadJSON(t, paths[0])
}
