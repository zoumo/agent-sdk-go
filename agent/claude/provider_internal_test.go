package agentclaude

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/claude"
	claudetypes "github.com/zoumo/agent-sdk-go/client/claude/types"
	"github.com/zoumo/agent-sdk-go/mcp"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestConfigIsCopiedAndNativeOptionsTargetResume(t *testing.T) {
	forward := true
	config := Config{
		Launch: &LaunchOptions{Executable: "claude-fixture", Env: processenv.Complete(nil)},
		Initialize: &claudetypes.InitializeOptions{
			Hooks:               json.RawMessage(`{"hook":"fixed"}`),
			Agents:              json.RawMessage(`{"agent":"fixed"}`),
			ForwardSubagentText: &forward,
		},
		ChildDetailPolicy: claude.ChildDetailPreserve,
		Subagents: claude.SubagentOptions{
			History: []claude.SubagentHistory{{SessionID: "session", TaskID: "task"}},
		},
	}
	provider := New(config)

	config.Launch.Env = config.Launch.Env.WithOverrides("MUTATED=1")
	forward = false
	config.Initialize.Hooks[1] = 'X'
	config.Initialize.Agents[1] = 'X'
	config.Subagents.History[0].TaskID = "mutated"

	assert.NotNil(t, provider.config.Launch.Env.Entries())
	assert.Empty(t, provider.config.Launch.Env.Entries())
	require.NotNil(t, provider.config.Initialize)
	require.NotNil(t, provider.config.Initialize.ForwardSubagentText)
	assert.True(t, *provider.config.Initialize.ForwardSubagentText)
	assert.JSONEq(t, `{"hook":"fixed"}`, string(provider.config.Initialize.Hooks))
	assert.JSONEq(t, `{"agent":"fixed"}`, string(provider.config.Initialize.Agents))
	assert.Equal(t, "task", provider.config.Subagents.History[0].TaskID)

	options := provider.nativeOptions(
		"/workspace",
		"resume-id",
		agent.ToolOptions{},
		nil,
		agent.SessionConfig{},
	)
	assert.Equal(t, "claude-fixture", options.CLIPath)
	assert.Equal(t, "/workspace", options.WorkDir)
	assert.Equal(t, "resume-id", options.ResumeID)
	assert.Equal(t, claude.ChildDetailPreserve, options.ChildDetailPolicy)
}

func TestZeroEnvironmentInherits(t *testing.T) {
	provider := New(Config{})
	assert.True(t, provider.config.Launch.Env.Empty())
}

func TestReplaySessionIdentityGenerationFailureDoesNotLaunch(t *testing.T) {
	provider := New(Config{Launch: &LaunchOptions{Executable: "/nonexistent"}})
	provider.streams = func(context.Context, claude.SessionOptions) (streamOpen, error) {
		return streamOpen{}, errors.New("injected transport must not be used")
	}
	provider.newSessionID = func() (string, error) { return "", errors.New("random unavailable") }
	ctx := context.Background()
	_, err := provider.Start(ctx)
	require.NoError(t, err)
	opened, err := provider.Open(ctx, agent.OpenOptions{Cwd: t.TempDir()})
	require.Nil(t, opened)
	var classified *agent.Error
	require.ErrorAs(t, err, &classified)
	assert.Equal(t, agent.ErrorUnavailable, classified.Code)
	assert.Equal(t, ErrorReasonSessionIDFailed, classified.Reason)
	require.NoError(t, provider.Stop(ctx))
}

func TestNativeOptionsDisableQuestionsOnlyWhenRequested(t *testing.T) {
	provider := New(Config{})
	enabled := true
	disabled := false

	assert.Empty(t,
		provider.nativeOptions(
			"/workspace",
			"",
			agent.ToolOptions{Elicitation: &enabled},
			nil,
			agent.SessionConfig{},
		).DisallowedTools,
	)
	assert.Equal(t,
		[]string{"AskUserQuestion"},
		provider.nativeOptions(
			"/workspace",
			"",
			agent.ToolOptions{Elicitation: &disabled},
			nil,
			agent.SessionConfig{},
		).DisallowedTools,
	)
}

func TestFormAnswersValidatesNativeQuestionShapes(t *testing.T) {
	questions := map[string]claude.Question{
		"Which format?":   {},
		"Which sections?": {MultiSelect: true},
	}
	tests := []struct {
		name    string
		content map[string]any
		code    agent.ErrorCode
		reason  string
	}{
		{
			name:    "missing answers",
			content: map[string]any{},
			code:    agent.ErrorInvalidArgument,
			reason:  agent.ErrorReasonInvalidFormAnswer,
		},
		{
			name: "unknown question",
			content: map[string]any{"answers": map[string]any{
				"Other?": "json",
			}},
			code:   agent.ErrorInvalidArgument,
			reason: agent.ErrorReasonUnknownFormQuestion,
		},
		{
			name: "array for single select",
			content: map[string]any{"answers": map[string]any{
				"Which format?": []any{"json", "yaml"},
			}},
			code:   agent.ErrorInvalidArgument,
			reason: agent.ErrorReasonInvalidFormAnswer,
		},
		{
			name: "non-string multi select label",
			content: map[string]any{"answers": map[string]any{
				"Which sections?": []any{"intro", json.Number("1")},
			}},
			code:   agent.ErrorInvalidArgument,
			reason: agent.ErrorReasonInvalidFormAnswer,
		},
		{
			name: "non string answer",
			content: map[string]any{"answers": map[string]any{
				"Which format?": json.Number("1"),
			}},
			code:   agent.ErrorInvalidArgument,
			reason: agent.ErrorReasonInvalidFormAnswer,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := formAnswers(test.content, questions)
			require.Error(t, err)
			assert.Equal(t, test.code, agent.CodeOf(err))
			var classified *agent.Error
			require.ErrorAs(t, err, &classified)
			assert.Equal(t, test.reason, classified.Reason)
		})
	}

	answers, err := formAnswers(map[string]any{
		"answers": map[string]any{
			"Which format?":   "json",
			"Which sections?": []any{"intro", "end"},
		},
	}, questions)
	require.NoError(t, err)
	format := "json"
	sections := "intro, end"
	assert.Equal(t, map[string]claude.QuestionAnswer{
		"Which format?":   {Text: &format},
		"Which sections?": {Text: &sections},
	}, answers)

	for _, labels := range []any{[]any{"intro", "end"}, []string{"intro", "end"}} {
		answers, err := formAnswers(map[string]any{
			"answers": map[string]any{"Which sections?": labels},
		}, questions)
		require.NoError(t, err)
		assert.Equal(t, map[string]claude.QuestionAnswer{
			"Which sections?": {Text: &sections},
		}, answers)
	}
}

func TestAnswerTerminalOutcomePreservesTerminalMapping(t *testing.T) {
	tests := []struct {
		name        string
		cause       error
		err         error
		wantOutcome agent.InteractionOutcome
		wantReason  string
		wantCode    agent.ErrorCode
	}{
		{
			name:        "unknown",
			cause:       claude.ErrUnknownOutcome,
			err:         notSentAnswerError(),
			wantOutcome: agent.InteractionFailed,
			wantReason:  agent.ErrorReasonAnswerOutcomeUnknown,
			wantCode:    agent.ErrorOutcomeUnknown,
		},
		{
			name:        "used",
			cause:       claude.ErrPermissionUsed,
			err:         notSentAnswerError(),
			wantOutcome: agent.InteractionExpired,
			wantReason:  agent.ErrorReasonNativeRequestEnded,
			wantCode:    agent.ErrorFailedPrecondition,
		},
		{
			name:        "stale",
			cause:       claude.ErrPermissionStale,
			err:         notSentAnswerError(),
			wantOutcome: agent.InteractionExpired,
			wantReason:  agent.ErrorReasonNativeRequestEnded,
			wantCode:    agent.ErrorFailedPrecondition,
		},
		{
			name:        "canceled",
			cause:       claude.ErrPermissionCancelled,
			err:         notSentAnswerError(),
			wantOutcome: agent.InteractionCancelled,
			wantReason:  agent.ErrorReasonNativeRequestEnded,
			wantCode:    agent.ErrorFailedPrecondition,
		},
		{
			name:        "closed",
			cause:       claude.ErrClosed,
			err:         notSentAnswerError(),
			wantOutcome: agent.InteractionCancelled,
			wantReason:  agent.ErrorReasonSessionClosed,
			wantCode:    agent.ErrorClosed,
		},
		{
			name:        "unknown answer without cause",
			err:         claude.ErrUnknownOutcome,
			wantOutcome: agent.InteractionFailed,
			wantReason:  agent.ErrorReasonAnswerOutcomeUnknown,
			wantCode:    agent.ErrorOutcomeUnknown,
		},
		{
			name:        "used answer without cause",
			err:         claude.ErrPermissionUsed,
			wantOutcome: agent.InteractionExpired,
			wantReason:  agent.ErrorReasonNativeRequestEnded,
			wantCode:    agent.ErrorFailedPrecondition,
		},
		{
			name:        "stale answer without cause",
			err:         claude.ErrPermissionStale,
			wantOutcome: agent.InteractionExpired,
			wantReason:  agent.ErrorReasonNativeRequestEnded,
			wantCode:    agent.ErrorFailedPrecondition,
		},
		{
			name:        "canceled answer without cause",
			err:         claude.ErrPermissionCancelled,
			wantOutcome: agent.InteractionCancelled,
			wantReason:  agent.ErrorReasonNativeRequestEnded,
			wantCode:    agent.ErrorFailedPrecondition,
		},
		{
			name:        "closed answer without cause",
			err:         claude.ErrClosed,
			wantOutcome: agent.InteractionCancelled,
			wantReason:  agent.ErrorReasonSessionClosed,
			wantCode:    agent.ErrorClosed,
		},
		{
			name:        "unknown outranks joined cancellation",
			err:         errors.Join(claude.ErrPermissionCancelled, claude.ErrUnknownOutcome),
			wantOutcome: agent.InteractionFailed,
			wantReason:  agent.ErrorReasonAnswerOutcomeUnknown,
			wantCode:    agent.ErrorOutcomeUnknown,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requestContext := context.Background()
			if test.cause != nil {
				var cancel context.CancelCauseFunc
				requestContext, cancel = context.WithCancelCause(requestContext)
				cancel(test.cause)
			}
			outcome, reason := answerTerminalOutcome(requestContext, test.err)
			assert.Equal(t, test.wantOutcome, outcome)
			assert.Equal(t, test.wantReason, reason)

			err := interactionAnswerError(reason, test.err)
			assert.Equal(t, test.wantCode, agent.CodeOf(err))
			var classified *agent.Error
			require.ErrorAs(t, err, &classified)
			assert.Equal(t, test.wantReason, classified.Reason)
		})
	}
}

func notSentAnswerError() error {
	return &claude.DispatchError{Op: "permission answer", State: claude.NotSent, Err: context.Canceled}
}

func TestInitBufferRejectsExcessEventsAndBytes(t *testing.T) {
	t.Run("events", func(t *testing.T) {
		var buffer initBuffer
		for range maxInitBufferedEvents {
			require.NoError(t, buffer.add(claude.Received{}))
		}
		err := buffer.add(claude.Received{})
		assert.Equal(t, agent.ErrorResourceExhausted, agent.CodeOf(err))
	})

	t.Run("bytes", func(t *testing.T) {
		var buffer initBuffer
		err := buffer.add(claude.Received{Raw: make([]byte, maxInitBufferedBytes+1)})
		assert.Equal(t, agent.ErrorResourceExhausted, agent.CodeOf(err))
	})
}

// The pinned embedded bridge validates a reviewed startup declaration, not the
// complete executable argv. SDK feature and MCP options still reach OpenStreams
// intact.
func TestEmbeddedStartupDeclarationKeepsFullSDKFeatureOptions(t *testing.T) {
	options := claude.SessionOptions{
		Model:                           "synthetic",
		ResumeID:                        "resume-id",
		DisallowedTools:                 []string{"AskUserQuestion"},
		PermissionMode:                  claude.PermissionModeAuto,
		Sandbox:                         &claude.SandboxOptions{Enabled: new(true)},
		AllowDangerouslySkipPermissions: true,
		MCPServers: []mcp.Server{{
			Name:      "fixture",
			Transport: mcp.TransportStdio,
			Command:   "fixture-mcp",
		}},
	}
	declaration, err := TestifyNativeArgs(options)
	require.NoError(t, err)
	assert.Contains(t, declaration, "--model=synthetic")
	assert.Contains(t, declaration, "--resume=resume-id")
	assert.NotContains(t, declaration, "--disallowedTools=AskUserQuestion")
	assert.NotContains(t, strings.Join(declaration, "\n"), "--mcp-config=")
	assert.NotContains(t, declaration, "--permission-mode=auto")
	assert.NotContains(t, declaration, `--settings={"sandbox":{"enabled":true}}`)
	assert.NotContains(t, declaration, "--allow-dangerously-skip-permissions")
	full, err := claude.NativeArgs(options)
	require.NoError(t, err)
	assert.Contains(t, full, "--disallowedTools=AskUserQuestion")
	assert.Contains(t, full, "--await-initialize")
	assert.NotContains(t, strings.Join(full, "\n"), "--mcp-config")
	assert.Contains(t, full, "--permission-mode=auto")
	assert.Contains(t, full, `--settings={"sandbox":{"enabled":true}}`)
	assert.Contains(t, full, "--allow-dangerously-skip-permissions")
	assert.Equal(t, []string{"AskUserQuestion"}, options.DisallowedTools)
}
