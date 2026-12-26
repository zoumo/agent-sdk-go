package record

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

type prepareOncePolicy struct {
	command  string
	prepares int
}

func (p *prepareOncePolicy) Prepare(ctx context.Context, run lifecycle.RecordContext, trackProbe lifecycle.RecordProbeTracker) (tool.Object, error) {
	p.prepares++
	return prepareOfficialCapture(ctx, run, p.command, []string{"app-server"}, nil, false, trackProbe)
}

func (*prepareOncePolicy) Capture(context.Context, lifecycle.RecordContext) error {
	return errors.New("synthetic capture stop")
}

func (*prepareOncePolicy) Package(context.Context, lifecycle.RecordContext) (*corpus.Material, error) {
	return nil, errors.New("unexpected package")
}

func TestOfficialPreparationRunsNativeProbeOncePerExecution(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	config := filepath.Join(root, "config")
	require.NoError(t, os.MkdirAll(home, 0o700))
	require.NoError(t, os.MkdirAll(config, 0o700))
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", config)
	command := filepath.Join(root, "synthetic-agent")
	countPath := command + ".probe-count"
	t.Setenv("PROBE_COUNT", countPath)
	require.NoError(t, os.WriteFile(command, []byte("#!/bin/sh\n[ -z \"${PROBE_COUNT+x}\" ] || exit 7\nprintf 'probe\\n' >> \"$0.probe-count\"\nprintf 'synthetic-native\\n'\n"), 0o700))

	fixtureDir := filepath.Join(root, "fixture")
	_, err := lifecycle.Prepare(lifecycle.PrepareOptions{FixtureDir: fixtureDir, Agent: "codex", Case: "session.disconnect-remote"})
	require.NoError(t, err)

	policy := &prepareOncePolicy{command: command}
	for _, connection := range []string{"main", "probe"} {
		_, err := lifecycle.RunRecord(t.Context(), lifecycle.RecordRequest{
			FixtureDir: fixtureDir,
			Connection: connection,
			Args:       []string{"--fixture-dir", fixtureDir, "--cmd", command, "--"},
			Timeout:    time.Second,
			Target:     "local",
		}, policy)
		require.ErrorContains(t, err, "synthetic capture stop")
	}

	require.Equal(t, 2, policy.prepares, "both connections must load the effective prepared plan")
	count, err := os.ReadFile(countPath)
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(count), "probe\n"))
}
