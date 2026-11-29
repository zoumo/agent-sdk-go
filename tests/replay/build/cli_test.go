package build

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest"
)

func buildCLI(t *testing.T, race bool) string {
	t.Helper()
	name := "AGENT_REPLAY_NORMAL_BIN"
	if race {
		name = "AGENT_REPLAY_RACE_BIN"
	}
	if binary := os.Getenv(name); binary != "" {
		require.NoError(t, testutil.ValidateBinary(binary, race))
		return binary
	}
	root, err := testutil.RepositoryRoot()
	require.NoError(t, err)
	binary := filepath.Join(t.TempDir(), "agent-replay")
	args := []string{"build", "-o", binary}
	if race {
		args = append(args, "-race")
	}
	cmd := exec.CommandContext(t.Context(), "go", append(args, "./cmd/agent-replay")...)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	return binary
}

func TestExpectedBusinessFailureCannotHideSubprocessRace(t *testing.T) {
	root := t.TempDir()
	source, binary := filepath.Join(root, "race.go"), filepath.Join(root, "race-fixture")
	// Two writes without a happens-before edge intentionally exercise the runtime.
	require.NoError(t, os.WriteFile(source, []byte(`package main
import "fmt"
func main() {
 var value int
 start, done := make(chan struct{}), make(chan struct{})
 for range 2 { go func() { <-start; value++; done <- struct{}{} }() }
 close(start); <-done; <-done
 fmt.Println(value)
}
`), 0o600))
	cmd := exec.CommandContext(t.Context(), "go", "build", "-race", "-o", binary, source)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	t.Setenv("GORACE", os.Getenv("GORACE"))
	guard, err := testutil.PrepareRaceGuard()
	require.NoError(t, err)
	// Route through a controlled launcher whose input env deliberately lacks GORACE.
	launcher := filepath.Join(root, "launcher")
	require.NoError(t, os.WriteFile(launcher, []byte("#!/bin/sh\n"+testutil.RaceShellExport()+"exec '"+binary+"'\n"), 0o700))
	cmd = exec.CommandContext(t.Context(), launcher)
	cmd.Env = []string{"PATH=/missing"}
	out, err = cmd.CombinedOutput()
	require.Error(t, err, "%s", out) // An expected business failure alone would pass.
	require.Equal(t, 1, guard(0), "subprocess race must override a successful test result")
}
