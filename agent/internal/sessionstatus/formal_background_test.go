package sessionstatus

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func formalWork(t *testing.T, id string) agent.BackgroundWork {
	t.Helper()
	cancel, err := agent.NewBackgroundCancel(json.RawMessage(`{"taskId":"` + id + `"}`))
	require.NoError(t, err)
	return agent.BackgroundWork{Type: agent.BackgroundToolCall, ToolCallID: id, Cancel: cancel}
}

func TestFormalBackgroundCredential(t *testing.T) {
	var background Background
	work := formalWork(t, "same")
	_, err := background.Replace([]agent.BackgroundWork{work})
	require.NoError(t, err)
	first := background.Snapshot(agent.StateIdle).Background[0].Cancel
	require.False(t, first.Equal(work.Cancel), "snapshot exposed native cancel object")
	resolved, err := background.Resolve(first)
	require.NoError(t, err)
	require.True(t, work.Cancel.Equal(resolved), "snapshot credential did not resolve to native input")
	background.Invalidate()
	_, err = background.Replace([]agent.BackgroundWork{formalWork(t, "same")})
	require.NoError(t, err)
	second := background.Snapshot(agent.StateIdle).Background[0].Cancel
	require.NotEqual(t, first, second, "credential was not reissued")
}

func TestFormalBackgroundGeneration(t *testing.T) {
	var background Background
	work := formalWork(t, "same")
	_, err := background.Replace([]agent.BackgroundWork{work})
	require.NoError(t, err)
	old := background.Snapshot(agent.StateIdle).Background[0].Cancel
	work = formalWork(t, "other-native")
	work.ToolCallID = "same"
	_, err = background.Replace([]agent.BackgroundWork{work})
	require.NoError(t, err)
	_, err = background.Resolve(old)
	require.Error(t, err, "old credential remained authorized")
}

func TestFormalBackgroundSampling(t *testing.T) {
	var background Background
	work := formalWork(t, "sampling")
	_, err := background.Replace([]agent.BackgroundWork{work})
	require.NoError(t, err)
	background.Invalidate()
	require.Empty(t, background.Snapshot(agent.StateIdle).Background,
		"in-flight sample was not released")
	_, err = background.Resolve(work.Cancel)
	require.Error(t, err, "in-flight sample was not released")
}

func TestFormalBackgroundForeground(t *testing.T) {
	var background Background
	work := formalWork(t, "foreground")
	_, err := background.Replace([]agent.BackgroundWork{work})
	require.NoError(t, err)
	old := background.Snapshot(agent.StateIdle).Background[0].Cancel
	newWork := formalWork(t, "foreground-new")
	newWork.ToolCallID = "foreground"
	_, err = background.Replace([]agent.BackgroundWork{newWork})
	require.NoError(t, err)
	_, err = background.Resolve(old)
	require.Error(t, err, "sampling admitted after close")
}
