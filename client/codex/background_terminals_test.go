package codex

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/codex/types"
)

func TestBackgroundTerminalNegotiation(t *testing.T) {
	for _, tc := range []struct {
		name         string
		userAgent    string
		experimental bool
		probe        bool
	}{
		{"disabled", "Codex Desktop/0.177.3 (test)", false, false},
		{"old", "codex-cli/0.177.2 (test)", true, false},
		{"unknown", "test", true, false},
		{"current", "Codex Desktop/0.177.3 (test)", true, true},
		{"later", "codex-cli/0.178.0 (test)", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newClient(DefaultLimits())
			var err error
			c.serverInfo, err = json.Marshal(types.InitializeResponse{UserAgent: tc.userAgent})
			require.NoError(t, err)
			c.experimentalAPI = tc.experimental
			s := &Session{client: c, root: "test-thread"}
			require.Equal(t, tc.probe, s.ShouldProbeBackgroundTerminals())
			if !tc.experimental {
				list, err := s.ListBackgroundTerminals(t.Context())
				require.ErrorIs(t, err, ErrUnsupportedBackgroundTerminals)
				assert.Nil(t, list)
				stopped, err := s.TerminateBackgroundTerminal(t.Context(), "process")
				require.ErrorIs(t, err, ErrUnsupportedBackgroundTerminals)
				assert.False(t, stopped)
			}
		})
	}
}
