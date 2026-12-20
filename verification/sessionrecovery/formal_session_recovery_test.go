package sessionrecovery_test

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func source(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile("../../" + path)
	require.NoError(t, err)
	return string(data)
}

func TestFormalSessionRecoveryArchive(t *testing.T) {
	text := source(t, "agent/codex/history.go")
	require.Contains(t, text, "if requireUnarchived")
	require.Contains(t, text, "if archived {")
}

func TestFormalSessionRecoveryIdentity(t *testing.T) {
	text := source(t, "agent/codex/history.go")
	require.Contains(t, text, "if !sameResumeThread(before, after) || !sameHistoryThread(resp.Thread, after) {")
	require.Contains(t, text, "sameHistoryThread(resp.Thread, after)")
	require.Contains(t, text, "resume changed Codex history source")
}

func TestFormalSessionRecoveryReplay(t *testing.T) {
	text := source(t, "agent/codex/history.go")
	index := strings.Index(text, "s.stream.EnableReplay")
	require.Greater(t, index, strings.Index(text, "sameHistoryThread(resp.Thread, after)"), "EnableReplay ordering contract")
	require.NotContains(t, text, "_ = s.stream.EnableReplay")
}

func TestFormalSessionRecoveryControl(t *testing.T) {
	text := source(t, "agent/codex/session.go")
	require.Contains(t, text, "if s.recoveringLocked() {")
	require.NotContains(t, text, "if false && s.recoveringLocked()")
	require.Contains(t, text, "return codexInputNotApplied(false), recoveringError()", "recoveringLocked gate")
}

func TestFormalSessionRecoveryGeneration(t *testing.T) {
	text := source(t, "client/codex/session_observation.go")
	require.Contains(t, text, "if s.closed || s.generation > generation", "generation fence")
}

func TestFormalSessionRecoveryRelease(t *testing.T) {
	text := source(t, "agent/internal/corelease/corelease.go")
	require.Equal(t, 1, strings.Count(text, "return true, l.stopErr"), "release exactly once")
	require.NotContains(t, text, "_ = l.release(ctx, l.resource)")
}

func TestSessionRecoveryReplayCoverage(t *testing.T) {
	require.NotEmpty(t, agent.HistoryMainSession)
}
