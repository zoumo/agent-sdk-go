package record

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
)

func TestClaudeAdmissionMCPFixture(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node is required to run the Claude fixture")
	}
	const request = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"replay_token","arguments":{}}}`
	for _, transport := range []string{"stdio", "http"} {
		t.Run(transport, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			root := t.TempDir()
			fixture, err := startClaudeMCPFixture(ctx, root, transport)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, fixture.close()) })
			require.Error(t, fixture.seal(root), "discovery alone cannot seal a tool result")
			var data []byte
			if transport == "stdio" {
				cmd := exec.CommandContext(ctx, tool.Str(fixture.server["command"]), tool.Strings(fixture.server["args"])...)
				cmd.Stdin = strings.NewReader(request + "\n")
				data, err = cmd.Output()
				require.NoError(t, err)
			} else {
				client := &http.Client{Transport: &http.Transport{}}
				defer client.CloseIdleConnections()
				call, err := http.NewRequestWithContext(ctx, http.MethodPost, tool.Str(fixture.server["url"]), strings.NewReader(request))
				require.NoError(t, err)
				response, err := client.Do(call)
				require.NoError(t, err)
				defer response.Body.Close()
				require.Equal(t, http.StatusOK, response.StatusCode)
				data, err = io.ReadAll(response.Body)
				require.NoError(t, err)
			}
			require.NoError(t, fixture.seal(root))
			var sealed corpus.ClaudeMCPCall
			require.NoError(t, tool.ReadJSON(filepath.Join(root, corpus.ClaudeMCPReceipt), &sealed))
			var reply struct {
				Result struct{ Content []struct{ Text string } }
			}
			require.NoError(t, json.Unmarshal(data, &reply))
			require.Len(t, reply.Result.Content, 1)
			require.Equal(t, sealed.Marker, reply.Result.Content[0].Text)
			require.Equal(t, transport, sealed.Transport)
		})
	}
}
