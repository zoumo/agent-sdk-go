package record

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

func TestPiResumeFileBindsMainHistory(t *testing.T) {
	dir, workspace := t.TempDir(), t.TempDir()
	const name = "fixture_session-one.jsonl"
	session := filepath.Join(dir, name)
	header, err := json.Marshal(tool.Object{
		"type": "session", "id": "session-one", "cwd": workspace, "timestamp": "2026-01-01T00:00:00Z",
	})
	require.NoError(t, err)
	data := append(header, '\n')
	require.NoError(t, os.WriteFile(session, data, 0o600))

	for _, tc := range []struct {
		name, file, id, digest, cwd, failure string
	}{
		{"same native session", name, "session-one", tool.DigestBytes(data), workspace, ""},
		{"changed hash", name, "session-one", "changed", workspace, "changed before Resume"},
		{"wrong ID", name, "session-two", tool.DigestBytes(data), workspace, "identity or workspace"},
		{"wrong workspace", name, "session-one", tool.DigestBytes(data), dir, "identity or workspace"},
		{"outside history", "../" + name, "session-one", tool.DigestBytes(data), workspace, "nonlocal history filename"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handoff := filepath.Join(t.TempDir(), "pi-resume.json")
			require.NoError(t, tool.WriteJSON(handoff, tool.Object{"File": tc.file, "SessionID": tc.id, "SHA256": tc.digest}))
			got, err := piResumeFile(dir, tc.cwd, handoff)
			if tc.failure != "" {
				require.ErrorContains(t, err, tc.failure)
				require.Empty(t, got)
				return
			}
			require.NoError(t, err)
			require.Equal(t, session, got)
		})
	}
}
