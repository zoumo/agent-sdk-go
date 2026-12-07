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

func TestClaudeAdmissionMCPFixtureModern(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node is required to run the Claude fixture")
	}
	const version = corpus.MCPProtocolVersion2026
	meta := `{"io.modelcontextprotocol/protocolVersion":"` + version + `","io.modelcontextprotocol/clientCapabilities":{}}`
	requests := []string{
		`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":` + meta + `}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{"_meta":` + meta + `}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"replay_token","arguments":{},"_meta":` + meta + `}}`,
	}
	for _, transport := range []string{"stdio", "http"} {
		t.Run(transport, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			root := t.TempDir()
			fixture, err := startClaudeMCPFixture(ctx, root, transport)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, fixture.close()) })

			var replies []json.RawMessage
			if transport == "stdio" {
				cmd := exec.CommandContext(ctx, tool.Str(fixture.server["command"]), tool.Strings(fixture.server["args"])...)
				cmd.Stdin = strings.NewReader(strings.Join(requests, "\n") + "\n")
				data, err := cmd.Output()
				require.NoError(t, err)
				for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
					replies = append(replies, json.RawMessage(line))
				}
			} else {
				for index, request := range requests {
					replies = append(replies, postClaudeMCPFixture(t, ctx, tool.Str(fixture.server["url"]), request,
						[]string{"server/discover", "tools/list", "tools/call"}[index], "replay_token"))
				}
			}
			require.Len(t, replies, len(requests))
			var discovered struct {
				Result struct {
					ResultType        string
					SupportedVersions []string
					Capabilities      map[string]json.RawMessage
				}
			}
			require.NoError(t, json.Unmarshal(replies[0], &discovered))
			require.Equal(t, "complete", discovered.Result.ResultType)
			require.Equal(t, []string{version}, discovered.Result.SupportedVersions)
			require.Contains(t, discovered.Result.Capabilities, "tools")
			var listed struct {
				Result struct {
					ResultType string
					Tools      []struct{ Name string }
				}
			}
			require.NoError(t, json.Unmarshal(replies[1], &listed))
			require.Equal(t, "complete", listed.Result.ResultType)
			require.Len(t, listed.Result.Tools, 1)
			require.Equal(t, "replay_token", listed.Result.Tools[0].Name)
			var called struct {
				Result struct {
					ResultType string
					Content    []struct{ Text string }
				}
			}
			require.NoError(t, json.Unmarshal(replies[2], &called))
			require.Equal(t, "complete", called.Result.ResultType)
			require.Len(t, called.Result.Content, 1)

			require.NoError(t, fixture.seal(root))
			var sealed corpus.ClaudeMCPCall
			require.NoError(t, tool.ReadJSON(filepath.Join(root, corpus.ClaudeMCPReceipt), &sealed))
			require.NotNil(t, sealed.Evidence)
			require.Equal(t, version, sealed.Evidence.ProtocolVersion)
			require.Equal(t, "server/discover", sealed.Evidence.FirstMethod)
			require.Equal(t, version, sealed.Evidence.FirstProtocolVersion)
			require.Equal(t, version, sealed.Evidence.CallProtocolVersion)
			require.Equal(t, transport, sealed.Evidence.Transport)
			require.Equal(t, sealed.Marker, sealed.Evidence.Marker)
			require.Equal(t, sealed.Marker, called.Result.Content[0].Text)
			legacy := sealed
			legacy.Evidence = nil
			require.NoError(t, corpus.ValidateClaudeMCPCall(legacy, transport))
			invalid := sealed
			invalidEvidence := *sealed.Evidence
			invalidEvidence.FirstMethod = "initialize"
			invalid.Evidence = &invalidEvidence
			require.ErrorContains(t, corpus.ValidateClaudeMCPCall(invalid, transport), "modern protocol")
		})
	}
}

func TestClaudeAdmissionMCPFixtureRejectsModernInitialize(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node is required to run the Claude fixture")
	}
	const version = corpus.MCPProtocolVersion2026
	const request = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"` + version + `"}}`
	for _, transport := range []string{"stdio", "http"} {
		t.Run(transport, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			fixture, err := startClaudeMCPFixture(ctx, t.TempDir(), transport)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, fixture.close()) })
			var reply []byte
			if transport == "stdio" {
				cmd := exec.CommandContext(ctx, tool.Str(fixture.server["command"]), tool.Strings(fixture.server["args"])...)
				cmd.Stdin = strings.NewReader(request + "\n")
				reply, err = cmd.Output()
				require.NoError(t, err)
			} else {
				reply = postClaudeMCPFixture(t, ctx, tool.Str(fixture.server["url"]), request, "initialize", "")
			}
			var rejection struct {
				Error struct {
					Code int
					Data struct{ Supported []string }
				}
			}
			require.NoError(t, json.Unmarshal(reply, &rejection))
			require.Equal(t, -32022, rejection.Error.Code)
			require.Equal(t, []string{version}, rejection.Error.Data.Supported)
		})
	}
}

func postClaudeMCPFixture(t *testing.T, ctx context.Context, address, body, method, name string) []byte {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(body))
	require.NoError(t, err)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("MCP-Protocol-Version", corpus.MCPProtocolVersion2026)
	request.Header.Set("Mcp-Method", method)
	if name != "" {
		request.Header.Set("Mcp-Name", name)
	}
	client := &http.Client{Transport: &http.Transport{}}
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	require.NoError(t, err)
	defer response.Body.Close()
	require.Equal(t, http.StatusOK, response.StatusCode)
	data, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	return data
}
