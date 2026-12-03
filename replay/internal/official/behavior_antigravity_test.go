package official

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

func TestAntigravityOfficialChecksSeparatePhasesAndMCPTransports(t *testing.T) {
	snapshot, err := lifecycle.EmbeddedBehaviors()
	require.NoError(t, err)
	selectCase := func(key string) catalog.BehaviorSelection {
		t.Helper()
		selected, err := snapshot.Resolve("antigravity", key, "")
		require.NoError(t, err)
		return selected
	}
	open := selectCase("config.append-system-instruction-at-open")
	resume := selectCase("config.replace-system-instruction-at-resume")
	report := tool.Object{"openInstruction": tool.Object{"sessionId": "session", "turn": 0}}
	checks, err := antigravityOfficialAssertions(open, report, "execution")
	require.NoError(t, err)
	require.Len(t, checks, 1)
	require.Equal(t, "open-instruction", checks[0].ID)
	_, err = antigravityOfficialAssertions(resume, report, "execution")
	require.ErrorContains(t, err, "resume-instruction")

	http := selectCase("tools.call-external-mcp[streamable-http]")
	report = tool.Object{"mcp": tool.Object{"transport": "stdio", "marker": "test"}}
	_, err = antigravityOfficialAssertions(http, report, "execution")
	require.ErrorContains(t, err, "streamable-http")
}
