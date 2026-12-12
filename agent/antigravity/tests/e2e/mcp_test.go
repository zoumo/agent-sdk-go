package e2e_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentantigravity "github.com/zoumo/agent-sdk-go/agent/antigravity"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/mcpe2e"
	"github.com/zoumo/agent-sdk-go/mcp"
)

// TestAntigravityNativeMCPMatrix proves the installed Antigravity build
// receives SDK-declared external MCP servers for both fixture negotiation
// modes, both transports, and both Open and Resume, and negotiates the modern
// protocol through its native ACP client.
func TestAntigravityNativeMCPMatrix(t *testing.T) {
	mcpe2e.RequireOptIn(t, "ANTIGRAVITY_E2E", "SDK_REAL_AGENT_E2E")
	cli, version := mcpe2e.RequireCLI(t, "ANTIGRAVITY_E2E_CLI", "ANTIGRAVITY_MCP_E2E_VERSION")
	t.Logf("Antigravity %s native MCP coverage", version)
	for _, mode := range []mcpe2e.MCPMode{mcpe2e.MCPDual, mcpe2e.MCPModern} {
		for _, transport := range []mcp.Transport{mcp.TransportStdio, mcp.TransportHTTP} {
			for _, operation := range []string{"open", "resume"} {
				t.Run(string(mode)+"/"+string(transport)+"/"+operation, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
					defer cancel()
					root, cwd := t.TempDir(), t.TempDir()
					provider, env := startAntigravityMCPProvider(t, ctx, cli, root)
					sessionID := ""
					if operation == "resume" {
						sessionID = bootstrapAntigravitySession(t, ctx, provider, cwd, env)
					}
					fixture := mcpe2e.StartAntigravityFixture(
						t, filepath.Join(root, "fixture"), string(transport), mode)
					options := agent.OpenOptions{
						Cwd: cwd, ProcessEnv: env,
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
					probeAntigravityMCP(t, ctx, session, fixture, transport)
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

func TestAntigravityLazyMCPApproval(t *testing.T) {
	mcpe2e.RequireOptIn(t, "ANTIGRAVITY_E2E", "SDK_REAL_AGENT_E2E")
	cli, _ := mcpe2e.RequireCLI(t, "ANTIGRAVITY_E2E_CLI", "ANTIGRAVITY_MCP_E2E_VERSION")
	for _, choice := range []agent.PermissionOptionKind{agent.PermissionAllow, agent.PermissionReject} {
		t.Run(string(choice), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			root, cwd := t.TempDir(), t.TempDir()
			provider, env := startAntigravityMCPProvider(t, ctx, cli, root)
			fixture := mcpe2e.StartAntigravityFixture(t, filepath.Join(root, "fixture"), string(mcp.TransportHTTP), mcpe2e.MCPModern)
			session, err := provider.Open(ctx, agent.OpenOptions{
				Cwd: cwd, ProcessEnv: env, PermissionPreset: agent.PermissionPresetManualReview,
				MCPServers: []mcp.Server{fixture.Server},
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = session.Close(context.Background()) })
			probeAntigravityMCPApproval(t, ctx, session, fixture, choice)
			require.NoError(t, session.Close(ctx))
		})
	}
}

func probeAntigravityMCPApproval(t *testing.T, ctx context.Context, session agent.Session, fixture *mcpe2e.Fixture, choice agent.PermissionOptionKind) {
	t.Helper()
	stream, err := session.Events()
	require.NoError(t, err)
	receipt, err := session.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "Call the fixture MCP tool once."}}},
	})
	require.NoError(t, err)
	require.Equal(t, new(true), receipt.Acceptance.Sent)
	var toolID string
	var result *agent.ToolResultPayload
	answered := false
	for {
		event, err := stream.Next(ctx)
		require.NoError(t, err)
		require.Equal(t, session.ID(), event.SessionID)
		switch payload := event.Payload.(type) {
		case agent.ToolCallPayload:
			require.Equal(t, "call_mcp_tool", payload.ToolName)
			require.Equal(t, agent.ToolProvider("mcp:fixture"), payload.Provider)
			if toolID != "" {
				require.Equal(t, toolID, payload.ToolCallID)
			}
			require.NotEmpty(t, payload.ToolCallID)
			toolID = payload.ToolCallID
		case agent.InteractionRequestedPayload:
			require.False(t, answered)
			require.Equal(t, toolID, payload.Request.ToolCallID)
			require.NotEmpty(t, toolID)
			require.NoFileExists(t, fixture.Audit)
			for _, option := range payload.Request.Options {
				if option.Kind != choice || option.Scope != agent.PermissionScopeOnce {
					continue
				}
				answer, err := session.Answer(ctx, payload.Interaction, agent.PermissionAnswer{
					Outcome: agent.PermissionSelected, OptionID: option.OptionID,
				})
				require.NoError(t, err)
				require.Equal(t, new(true), answer.Acceptance.Sent)
				answered = true
				break
			}
			require.True(t, answered, "permission menu omitted the selected option")
		case agent.ToolResultPayload:
			require.True(t, answered)
			require.Nil(t, result)
			require.Equal(t, toolID, payload.ToolCallID)
			require.Equal(t, "call_mcp_tool", payload.ToolName)
			require.Equal(t, agent.ToolProvider("mcp:fixture"), payload.Provider)
			result = &payload
		case agent.SessionErrorPayload:
			t.Fatalf("Antigravity native MCP approval failed: %s (%s)", payload.Message, payload.Reason)
		case agent.StateUpdatePayload:
			if payload.State == nil || *payload.State != agent.StateIdle {
				continue
			}
			require.Nil(t, payload.Error)
			require.Equal(t, "end_turn", payload.StopReason)
			require.NotNil(t, result)
			if choice == agent.PermissionAllow {
				require.Equal(t, "completed", result.Status)
				audit := fixture.ReadAntigravityAudit(t)
				audit.Evidence.RequireModern(t, string(mcp.TransportHTTP), audit.Evidence.Marker)
			} else {
				require.Contains(t, []string{"declined", "failed"}, result.Status)
				require.NoFileExists(t, fixture.Audit)
			}
			return
		}
	}
}

func startAntigravityMCPProvider(t *testing.T, ctx context.Context, cli, root string) (*agentantigravity.Core, map[string]string) {
	t.Helper()
	model := mcpe2e.StartGeminiModel(t, "controlled-mcp-probe")
	env := mcpe2e.AntigravityEnv(t, model.Endpoint)
	provider := agentantigravity.New(agentantigravity.Config{
		Launch:           &agentantigravity.LaunchOptions{Executable: cli},
		AuthMethod:       "gemini-api-key",
		DisableTelemetry: true,
		GeminiDir:        filepath.Join(root, "gemini"),
	})
	_, err := provider.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = provider.Stop(context.Background()) })
	return provider, env
}

func bootstrapAntigravitySession(t *testing.T, ctx context.Context, provider *agentantigravity.Core, cwd string, env map[string]string) string {
	t.Helper()
	session, err := provider.Open(ctx, agent.OpenOptions{Cwd: cwd, ProcessEnv: env})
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
			t.Fatalf("Antigravity bootstrap failed: %s (%s)", payload.Message, payload.Reason)
		case agent.StateUpdatePayload:
			if payload.State != nil && *payload.State == agent.StateIdle {
				require.Nil(t, payload.Error)
				require.Equal(t, "end_turn", payload.StopReason)
				sessionID := session.ID()
				require.NotEmpty(t, sessionID)
				require.NoError(t, session.Close(ctx))
				return sessionID
			}
		}
	}
}

func probeAntigravityMCP(t *testing.T, ctx context.Context, session agent.Session, fixture *mcpe2e.Fixture, transport mcp.Transport) {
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
			appendAntigravityText(&text, payload.Content)
		case agent.MessageChunk:
			appendAntigravityText(&text, payload.Content)
		case agent.ToolResultPayload:
			lazy := payload.ToolName == "call_mcp_tool" && payload.Provider == agent.ToolProvider("mcp:fixture")
			eager := payload.ToolName == "mcp_fixture_replay_token" && payload.Provider == agent.ToolProviderMCP
			if (lazy || eager) && payload.Status == "completed" {
				toolResult = true
			}
		case agent.SessionErrorPayload:
			t.Fatalf("Antigravity native MCP probe failed: %s (%s)", payload.Message, payload.Reason)
		case agent.StateUpdatePayload:
			if payload.State == nil || *payload.State != agent.StateIdle {
				continue
			}
			require.Nil(t, payload.Error)
			require.Equal(t, "end_turn", payload.StopReason)
			require.True(t, toolResult, "Antigravity turn finished without the fixture MCP tool result")
			audit := fixture.ReadAntigravityAudit(t)
			audit.Evidence.RequireModern(t, string(transport), audit.Evidence.Marker)
			require.Contains(t, text.String(), audit.Evidence.Marker,
				"Antigravity did not relay the fixture marker from the tool result")
			return
		}
	}
}

func appendAntigravityText(builder *strings.Builder, content []agent.ContentBlock) {
	for _, block := range content {
		if block.Text != nil {
			builder.WriteString(block.Text.Text)
		}
	}
}
