package e2e_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/mcpe2e"
	"github.com/zoumo/agent-sdk-go/mcp"
	"github.com/zoumo/agent-sdk-go/processenv"
)

// TestClaudeNativeMCPMatrix proves the installed Claude Code build receives
// SDK-declared external MCP servers for both fixture negotiation modes, both
// transports, and both Open and Resume, and negotiates the modern protocol
// through its native client.
func TestClaudeNativeMCPMatrix(t *testing.T) {
	mcpe2e.RequireOptIn(t, "CLAUDE_E2E", "SDK_REAL_AGENT_E2E")
	cli, version := mcpe2e.RequireCLI(t, "CLAUDE_E2E_CLI", "CLAUDE_MCP_E2E_VERSION")
	t.Logf("Claude Code %s native MCP coverage", version)
	for _, mode := range []mcpe2e.MCPMode{mcpe2e.MCPDual, mcpe2e.MCPModern} {
		for _, transport := range []mcp.Transport{mcp.TransportStdio, mcp.TransportHTTP} {
			for _, operation := range []string{"open", "resume"} {
				t.Run(string(mode)+"/"+string(transport)+"/"+operation, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
					defer cancel()
					root, cwd := t.TempDir(), t.TempDir()
					provider, model := startClaudeMCPProvider(t, ctx, cli)
					sessionID := ""
					if operation == "resume" {
						sessionID = bootstrapClaudeSession(t, ctx, provider, cwd, model.Model)
					}
					fixture := mcpe2e.StartClaudeFixture(
						t, filepath.Join(root, "fixture"), string(transport), mode)
					options := agent.OpenOptions{
						Cwd: cwd, Config: agent.SessionConfig{Model: model.Model},
						MCPServers: []mcp.Server{fixture.Server},
					}
					var (
						session agent.Session
						err     error
					)
					if operation == "resume" {
						session, err = provider.Resume(ctx, agent.ResumeOptions{
							SessionID: sessionID, OpenOptions: options,
						})
					} else {
						session, err = provider.Open(ctx, options)
					}
					require.NoError(t, err)
					t.Cleanup(func() { _ = session.Close(context.Background()) })
					probeClaudeMCP(t, ctx, session, fixture, transport)
					if operation == "resume" {
						require.Equal(t, sessionID, session.ID())
					}
					require.NoError(t, session.Close(ctx))
					t.Logf("%s %s %s completed a modern MCP call", mode, transport, operation)
				})
			}
		}
	}
}

func startClaudeMCPProvider(t *testing.T, ctx context.Context, cli string) (*agentclaude.Core, *mcpe2e.ClaudeModel) {
	t.Helper()
	model := mcpe2e.StartClaudeModel(t, "controlled-mcp-probe")
	provider := agentclaude.New(agentclaude.Config{
		Launch: &agentclaude.LaunchOptions{Executable: cli, Env: processenv.Complete(mcpe2e.ClaudeEnv(t, model.Endpoint, model.Model))},
	})
	_, err := provider.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = provider.Stop(context.Background()) })
	return provider, model
}

func bootstrapClaudeSession(t *testing.T, ctx context.Context, provider *agentclaude.Core, cwd, model string) string {
	t.Helper()
	session, err := provider.Open(ctx, agent.OpenOptions{
		Cwd: cwd, Config: agent.SessionConfig{Model: model},
	})
	require.NoError(t, err)
	stream, err := session.Events()
	require.NoError(t, err)
	_, err = session.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "MCP_BOOTSTRAP"}}},
	})
	require.NoError(t, err)
	for {
		event, err := stream.Next(ctx)
		require.NoError(t, err)
		switch payload := event.Payload.(type) {
		case agent.SessionErrorPayload:
			if claudeInformational(event) || claudeGap(payload.Reason) {
				continue
			}
			t.Fatalf("Claude bootstrap failed: %s (%s)", payload.Message, payload.Reason)
		case agent.StateUpdatePayload:
			if payload.State != nil && *payload.State == agent.StateIdle {
				require.Nil(t, payload.Error)
				sessionID := session.ID()
				require.NotEmpty(t, sessionID)
				require.NoError(t, session.Close(ctx))
				return sessionID
			}
		}
	}
}

func probeClaudeMCP(t *testing.T, ctx context.Context, session agent.Session, fixture *mcpe2e.Fixture, transport mcp.Transport) {
	t.Helper()
	stream, err := session.Events()
	require.NoError(t, err)
	receipt, err := session.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "Call the fixture MCP tool once."}}},
	})
	require.NoError(t, err)
	require.NotNil(t, receipt.Acceptance.Sent)
	require.True(t, *receipt.Acceptance.Sent)
	var text strings.Builder
	toolResult := false
	for {
		event, err := stream.Next(ctx)
		require.NoError(t, err)
		switch payload := event.Payload.(type) {
		case agent.AgentMessage:
			appendClaudeText(&text, payload.Content)
		case agent.MessageChunk:
			appendClaudeText(&text, payload.Content)
		case agent.ToolResultPayload:
			if payload.ToolName == "mcp__fixture__replay_token" && payload.Provider == agent.ToolProviderMCP {
				toolResult = true
			}
		case agent.SessionErrorPayload:
			if claudeInformational(event) || claudeGap(payload.Reason) {
				continue
			}
			t.Fatalf("Claude native MCP probe failed: %s (%s)", payload.Message, payload.Reason)
		case agent.StateUpdatePayload:
			if payload.State == nil || *payload.State != agent.StateIdle {
				continue
			}
			require.Nil(t, payload.Error)
			require.True(t, toolResult, "Claude turn finished without the fixture MCP tool result")
			receipts := fixture.ReadClaudeReceipts(t)
			require.Len(t, receipts, 1)
			require.Equal(t, "replay_token", receipts[0].Tool)
			require.Equal(t, string(transport), receipts[0].Transport)
			require.NotNil(t, receipts[0].Evidence, "the fixed fixture recorded no modern protocol evidence")
			receipts[0].Evidence.RequireModern(t, string(transport), receipts[0].Marker)
			require.Contains(t, text.String(), receipts[0].Marker, "Claude did not relay the fixture marker from the tool result")
			return
		}
	}
}

func claudeInformational(event agent.Event) bool {
	meta, ok := event.Meta["claude"].(map[string]any)
	return ok && meta["type"] == "system" && meta["subtype"] == "api_retry"
}

func claudeGap(reason string) bool {
	return reason == "native_relationship_gap" || reason == "assistant_block_coordinate_missing"
}

func appendClaudeText(builder *strings.Builder, content []agent.ContentBlock) {
	for _, block := range content {
		if block.Text != nil {
			builder.WriteString(block.Text.Text)
		}
	}
}
