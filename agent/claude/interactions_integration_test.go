package agentclaude_test

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	"github.com/zoumo/agent-sdk-go/client/claude"
)

func TestClaudePermissionAnswerOutcomes(t *testing.T) {
	tests := []struct {
		name         string
		requestID    string
		response     string
		toolName     string
		toolUseID    string
		selectedKind agent.PermissionOptionKind
		wantOutcome  agent.InteractionOutcome
	}{
		{
			name:      "allow once",
			requestID: "permission-allow",
			response: `>{"type":"control_response","response":{"subtype":"success",` +
				`"request_id":"permission-allow","response":{"behavior":"allow",` +
				`"updatedInput":{"file_path":"a.txt"}}}}`,
			toolName:     "Read",
			toolUseID:    "read-tool",
			selectedKind: agent.PermissionAllow,
			wantOutcome:  agent.InteractionAnswered,
		},
		{
			name:      "reject once",
			requestID: "permission-reject",
			response: `>{"type":"control_response","response":{"subtype":"success",` +
				`"request_id":"permission-reject","response":{"behavior":"deny",` +
				`"message":"User denied the request"}}}`,
			toolName:     "Read",
			toolUseID:    "read-tool",
			selectedKind: agent.PermissionReject,
			wantOutcome:  agent.InteractionAnswered,
		},
		{
			name:      "cancel",
			requestID: "permission-cancel",
			response: `>{"type":"control_response","response":{"subtype":"success",` +
				`"request_id":"permission-cancel","response":{"behavior":"deny",` +
				`"message":"User canceled the request"}}}`,
			toolName:    "Read",
			toolUseID:   "read-tool",
			wantOutcome: agent.InteractionCancelled,
		},
		{
			name:      "select cancel",
			requestID: "permission-cancel",
			response: `>{"type":"control_response","response":{"subtype":"success",` +
				`"request_id":"permission-cancel","response":{"behavior":"deny",` +
				`"message":"User canceled the request"}}}`,
			toolName:     "mcp__filesystem__read",
			selectedKind: agent.PermissionCancel,
			wantOutcome:  agent.InteractionCancelled,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cwd := t.TempDir()
			frames := []string{
				claudeSessionInitFrame(t, "native-permission", cwd),
				claudeStartOrSteerFrame(t, "run"),
				claudeStateFrame("native-permission", "running", "2026-11-07T14:00:00Z"),
				claudePermissionRequestFrame(
					test.requestID,
					test.toolName,
					test.toolUseID,
					`{"file_path":"a.txt"}`,
				),
				test.response,
				claudeStateFrame("native-permission", "running", "2026-11-07T14:00:03Z"),
				claudeSubmissionFrame(t, 2, "keep-open"),
			}
			session, stream := openClaudeInteractionSession(
				t,
				ctx,
				cwd,
				"passed",
				agent.ToolOptions{},
				frames...,
			)

			submitted, err := session.StartOrSteer(ctx, agent.Input{
				Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "run"}}},
			})
			require.NoError(t, err)
			assert.Equal(t, agent.InputApplied, submitted.Result)
			assert.NotEmpty(t, submitted.Submission)

			running := nextEvent(t, ctx, stream)
			assertStateUpdate(
				t,
				running,
				agent.StateUnknown,
				agent.StateRunning,
				time.Date(2026, 11, 7, 14, 0, 0, 0, time.UTC),
			)
			requiresAction := nextEvent(t, ctx, stream)
			assertStateUpdate(
				t,
				requiresAction,
				agent.StateRunning,
				agent.StateRequiresAction,
				requiresAction.Time,
			)
			snapshot := onlyPendingInteraction(t, session)
			published := nextEvent(t, ctx, stream)
			require.Equal(t, agent.EventInteractionRequested, snapshot.Type())
			require.Equal(t, published, snapshot)
			requested := snapshot.Payload.(agent.InteractionRequestedPayload)
			assert.Equal(t, agent.InteractionPermission, requested.Request.Kind)
			assert.Equal(t, test.toolUseID, requested.Request.ToolCallID)
			assert.Equal(t, "Read file", requested.Request.Title)
			assert.True(t, requested.Blocking)
			require.Equal(t, []agent.PermissionOption{
				{OptionID: "allow-once", Name: "Allow once", Kind: agent.PermissionAllow, Scope: agent.PermissionScopeOnce},
				{OptionID: "reject-once", Name: "Reject once", Kind: agent.PermissionReject, Scope: agent.PermissionScopeOnce},
				{OptionID: "cancel", Name: "Cancel", Kind: agent.PermissionCancel},
			}, requested.Request.Options)
			require.Len(t, requested.Request.Content, 1)
			text := requested.Request.Content[0].Text
			require.NotNil(t, text)
			assert.Contains(t, text.Text, `"file_path":"a.txt"`)
			text.Text = "changed"
			requested.Request.Options[0].Name = "changed"
			snapshot.Meta["claude"].(map[string]any)["subtype"] = "changed"
			fresh := onlyPendingInteraction(t, session)
			require.Equal(t, published, fresh)
			request := fresh.Payload.(agent.InteractionRequestedPayload).Request
			assert.Equal(t, "Allow once", request.Options[0].Name)
			assert.Contains(t, request.Content[0].Text.Text, `"file_path":"a.txt"`)
			assert.Equal(t, "can_use_tool", fresh.Meta["claude"].(map[string]any)["subtype"])

			answer := agent.PermissionAnswer{Outcome: agent.PermissionCancelled}
			if test.selectedKind != "" {
				for _, option := range requested.Request.Options {
					if option.Kind == test.selectedKind {
						answer = agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: option.OptionID}
						break
					}
				}
				require.NotEmpty(t, answer.OptionID)
			}
			receipt, err := session.Answer(ctx, requested.Interaction, answer)
			require.NoError(t, err)
			assert.Equal(t, requested.Interaction, receipt.Interaction)
			require.NotNil(t, receipt.Acceptance.Sent)
			assert.True(t, *receipt.Acceptance.Sent)
			require.Empty(t, pendingInteractionEvents(t, session))

			closed := nextClaudeInteractionClosed(t, ctx, stream)
			assert.Equal(t, requested.Interaction, closed.Interaction)
			assert.Equal(t, test.wantOutcome, closed.Outcome)
			assert.Equal(t, "native_state_advanced", closed.Reason)

			settled := nextEvent(t, ctx, stream)
			assertStateUpdate(
				t,
				settled,
				agent.StateRequiresAction,
				agent.StateRunning,
				time.Date(2026, 11, 7, 14, 0, 3, 0, time.UTC),
			)

			_, err = session.Answer(ctx, requested.Interaction, answer)
			require.Error(t, err)
			assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))

			_, err = session.StartOrSteer(ctx, agent.Input{
				Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "keep-open"}}},
			})
			require.NoError(t, err)
			require.NoError(t, session.Close(ctx))
			_, err = stream.Next(ctx)
			require.ErrorIs(t, err, io.EOF)
		})
	}
}

func TestClaudePermissionRejectsRepeatedAndPostCloseAnswers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	frames := []string{
		claudeSessionInitFrame(t, "native-repeat", cwd),
		claudeStartOrSteerFrame(t, "run"),
		claudeStateFrame("native-repeat", "running", "2026-11-07T14:10:00Z"),
		claudePermissionRequestFrame(
			"permission-repeat",
			"Read",
			"read-tool",
			`{"file_path":"a.txt"}`,
		),
		`>{"type":"control_response","response":{"subtype":"success",` +
			`"request_id":"permission-repeat","response":{"behavior":"allow",` +
			`"updatedInput":{"file_path":"a.txt"}}}}`,
		claudeSubmissionFrame(t, 2, "keep-open"),
	}
	session, stream := openClaudeInteractionSession(
		t,
		ctx,
		cwd,
		"passed",
		agent.ToolOptions{},
		frames...,
	)

	_, err := session.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "run"}}},
	})
	require.NoError(t, err)
	require.Equal(t, agent.StateRunning, nextStateValue(t, ctx, stream))
	require.Equal(t, agent.StateRequiresAction, nextStateValue(t, ctx, stream))
	requested := nextClaudeInteractionRequested(t, ctx, stream)

	answer := agent.PermissionAnswer{
		Outcome:  agent.PermissionSelected,
		OptionID: "allow-once",
	}
	receipt, err := session.Answer(ctx, requested.Interaction, answer)
	require.NoError(t, err)
	require.NotNil(t, receipt.Acceptance.Sent)
	assert.True(t, *receipt.Acceptance.Sent)

	_, err = session.Answer(ctx, requested.Interaction, answer)
	require.Error(t, err)
	assert.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))

	_, err = session.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "keep-open"}}},
	})
	require.NoError(t, err)
	require.NoError(t, session.Close(ctx))
	closed := nextClaudeInteractionClosed(t, ctx, stream)
	assert.Equal(t, requested.Interaction, closed.Interaction)
	assert.Equal(t, agent.InteractionAnswered, closed.Outcome)
	assert.Equal(t, agent.ErrorReasonSessionClosed, closed.Reason)

	_, err = session.Answer(ctx, requested.Interaction, answer)
	require.Error(t, err)
	assert.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
	_, err = stream.Next(ctx)
	require.ErrorIs(t, err, io.EOF)
}

func TestClaudeConcurrentAnswersHaveSingleAdmission(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	frames := []string{
		claudeSessionInitFrame(t, "native-concurrent", cwd),
		claudeStartOrSteerFrame(t, "run"),
		claudeStateFrame("native-concurrent", "running", "2026-11-07T14:15:00Z"),
		claudePermissionRequestFrame(
			"permission-concurrent",
			"Read",
			"read-tool",
			`{"file_path":"a.txt"}`,
		),
		`>{"type":"control_response","response":{"subtype":"success",` +
			`"request_id":"permission-concurrent","response":{"behavior":"allow",` +
			`"updatedInput":{"file_path":"a.txt"}}}}`,
	}
	session, stream := openClaudeInteractionSession(
		t,
		ctx,
		cwd,
		"passed",
		agent.ToolOptions{},
		frames...,
	)

	_, err := session.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "run"}}},
	})
	require.NoError(t, err)
	require.Equal(t, agent.StateRunning, nextStateValue(t, ctx, stream))
	require.Equal(t, agent.StateRequiresAction, nextStateValue(t, ctx, stream))
	requested := nextClaudeInteractionRequested(t, ctx, stream)

	start := make(chan struct{})
	results := make(chan error, 2)
	var workers sync.WaitGroup
	for range 2 {
		workers.Go(func() {
			<-start
			_, answerErr := session.Answer(
				ctx,
				requested.Interaction,
				agent.PermissionAnswer{
					Outcome:  agent.PermissionSelected,
					OptionID: "allow-once",
				},
			)
			results <- answerErr
		})
	}
	close(start)
	workers.Wait()
	close(results)

	var succeeded, rejected int
	for answerErr := range results {
		switch {
		case answerErr == nil:
			succeeded++
		case agent.CodeOf(answerErr) == agent.ErrorFailedPrecondition:
			rejected++
		default:
			require.NoError(t, answerErr)
		}
	}
	assert.Equal(t, 1, succeeded)
	assert.Equal(t, 1, rejected)

	require.NoError(t, session.Close(ctx))
	closed := nextClaudeInteractionClosed(t, ctx, stream)
	assert.Equal(t, requested.Interaction, closed.Interaction)
	assert.Equal(t, agent.InteractionAnswered, closed.Outcome)
	assert.Equal(t, agent.ErrorReasonSessionClosed, closed.Reason)
	_, err = stream.Next(ctx)
	require.ErrorIs(t, err, io.EOF)
}

func TestClaudeInteractionRefsAreSessionScopedAndOpaque(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	firstFrames := append([]string(nil), mockClaudeInit...)
	firstFrames = append(firstFrames,
		claudeSessionInitFrame(t, "native-scoped-first", cwd),
		claudeStartOrSteerFrame(t, "run"),
		claudeStateFrame("native-scoped-first", "running", "2026-11-07T14:17:00Z"),
		claudePermissionRequestFrame(
			"permission-scoped",
			"Read",
			"read-tool",
			`{"file_path":"a.txt"}`,
		),
		`>{"type":"control_response","response":{"subtype":"success",`+
			`"request_id":"permission-scoped","response":{"behavior":"allow",`+
			`"updatedInput":{"file_path":"a.txt"}}}}`,
	)
	secondFrames := append([]string(nil), mockClaudeInit...)
	secondFrames = append(secondFrames,
		claudeSessionInitFrame(t, "native-scoped-second", cwd),
		claudeSubmissionFrame(t, 2, "run-second"),
		claudeStateFrame("native-scoped-second", "running", "2026-11-07T14:18:00Z"),
		claudePermissionRequestFrame(
			"permission-scoped-second",
			"Read",
			"read-tool-second",
			`{"file_path":"b.txt"}`,
		),
		`>{"type":"control_response","response":{"subtype":"success",`+
			`"request_id":"permission-scoped-second","response":{"behavior":"allow",`+
			`"updatedInput":{"file_path":"b.txt"}}}}`,
	)
	firstPeer := prepareClaudePeer(t, "passed", firstFrames...)
	secondPeer := prepareClaudePeer(t, "passed", secondFrames...)
	provider := newTestClaudeProviderSequence(t, firstPeer, secondPeer)
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })

	_, err := provider.Start(ctx)
	require.NoError(t, err)
	first, err := provider.Open(ctx, agent.OpenOptions{Cwd: cwd})
	require.NoError(t, err)
	closeSessionOnCleanup(t, first)
	second, err := provider.Open(ctx, agent.OpenOptions{Cwd: cwd})
	require.NoError(t, err)
	closeSessionOnCleanup(t, second)

	firstStream, err := first.Events()
	require.NoError(t, err)
	_, err = first.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "run"}}},
	})
	require.NoError(t, err)
	require.Equal(t, agent.StateRunning, nextStateValue(t, ctx, firstStream))
	require.Equal(t, agent.StateRequiresAction, nextStateValue(t, ctx, firstStream))
	requested := nextClaudeInteractionRequested(t, ctx, firstStream)
	assert.NotEmpty(t, requested.Interaction)

	secondStream, err := second.Events()
	require.NoError(t, err)
	_, err = second.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "run-second"}}},
	})
	require.NoError(t, err)
	require.Equal(t, agent.StateRunning, nextStateValue(t, ctx, secondStream))
	require.Equal(t, agent.StateRequiresAction, nextStateValue(t, ctx, secondStream))
	secondRequested := nextClaudeInteractionRequested(t, ctx, secondStream)
	require.Equal(t, secondRequested, onlyPendingInteraction(t, second).Payload)
	require.Equal(t, requested, onlyPendingInteraction(t, first).Payload)
	assert.NotEmpty(t, secondRequested.Interaction)

	answer := agent.PermissionAnswer{
		Outcome:  agent.PermissionSelected,
		OptionID: "allow-once",
	}
	_, err = second.Answer(ctx, requested.Interaction, answer)
	require.Error(t, err)
	assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))

	_, err = first.Answer(ctx, agent.InteractionRef("forged"), answer)
	require.Error(t, err)
	assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))

	receipt, err := first.Answer(ctx, requested.Interaction, answer)
	require.NoError(t, err)
	require.NotNil(t, receipt.Acceptance.Sent)
	assert.True(t, *receipt.Acceptance.Sent)

	secondReceipt, err := second.Answer(ctx, secondRequested.Interaction, answer)
	require.NoError(t, err)
	require.NotNil(t, secondReceipt.Acceptance.Sent)
	assert.True(t, *secondReceipt.Acceptance.Sent)

	require.NoError(t, first.Close(ctx))
	require.NoError(t, second.Close(ctx))
	require.NoError(t, provider.Stop(ctx))
}

func TestClaudeResumeRetiresOldInteractionDespiteNativeIDReuse(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cwd, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	configDir := newResumeConfigDir(t)
	const sessionID = claudeResumePeerSessionID
	const nativeID = "permission-reused"
	transcript := writeResumeTranscript(t, configDir, resumeProjectKey(t, cwd), sessionID, cwd)
	running := strings.TrimPrefix(claudeStateFrame(sessionID, "running", "2026-11-07T14:18:00Z"), "<")
	request := strings.TrimPrefix(claudePermissionRequestFrame(nativeID, "Read", "read-tool", `{"file_path":"a.txt"}`), "<")
	late := strings.TrimPrefix(claudePermissionRequestFrame("late", "Read", "late-tool", `{"file_path":"b.txt"}`), "<")
	firstPeer := newClaudeResumePeer(t, claudeResumePeerScenario{
		CWD: cwd, TranscriptPath: transcript,
		BeforeInput: []string{resumeInitFrame(t, sessionID, cwd)},
		TurnFrames:  [][]string{{running, request}},
	})
	firstProvider := newResumeProvider(t, firstPeer.CLIPath, firstPeer.Env, configDir, 3*time.Second)
	agentclaude.SetSessionIDGeneratorForTest(firstProvider, func() (string, error) { return sessionID, nil })
	first, err := firstProvider.Open(ctx, agent.OpenOptions{Cwd: cwd})
	require.NoError(t, err)
	closeSessionOnCleanup(t, first)
	firstStream, err := first.Events()
	require.NoError(t, err)
	_, err = first.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "run"}}},
	})
	require.NoError(t, err)
	nextRequest := func(stream agent.EventStream, seeError func(agent.SessionErrorPayload)) agent.InteractionRequestedPayload {
		t.Helper()
		for {
			switch payload := nextEvent(t, ctx, stream).Payload.(type) {
			case agent.InteractionRequestedPayload:
				return payload
			case agent.SessionErrorPayload:
				if seeError != nil {
					seeError(payload)
				}
			}
		}
	}
	old := nextRequest(firstStream, nil)
	require.NoError(t, first.Close(ctx))
	require.Equal(t, old.Interaction, nextClaudeInteractionClosed(t, ctx, firstStream).Interaction)

	secondPeer := newClaudeResumePeer(t, claudeResumePeerScenario{
		CWD: cwd, TranscriptPath: transcript,
		Frames:      []string{resumeInitFrame(t, sessionID, cwd)},
		AfterStatus: []string{late, running, request},
	})
	secondProvider := newResumeProvider(t, secondPeer.CLIPath, secondPeer.Env, configDir, 3*time.Second)
	resumed, err := secondProvider.Resume(ctx, agent.ResumeOptions{
		SessionID: sessionID, OpenOptions: agent.OpenOptions{Cwd: cwd},
	})
	require.NoError(t, err)
	closeSessionOnCleanup(t, resumed)
	stream, err := resumed.Events()
	require.NoError(t, err)
	var reasons []string
	fresh := nextRequest(stream, func(payload agent.SessionErrorPayload) { reasons = append(reasons, payload.Reason) })
	require.Contains(t, reasons, "interaction_attribution_unknown")
	require.Equal(t, old.Request.ToolCallID, fresh.Request.ToolCallID)
	require.NotEqual(t, old.Interaction, fresh.Interaction)
	require.Equal(t, fresh, onlyPendingInteraction(t, resumed).Payload)
	answer := agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "allow-once"}
	_, err = resumed.Answer(ctx, old.Interaction, answer)
	require.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
	receipt, err := resumed.Answer(ctx, fresh.Interaction, answer)
	require.NoError(t, err)
	require.Equal(t, new(true), receipt.Acceptance.Sent)
	require.NoError(t, resumed.Close(ctx))

	data, err := os.ReadFile(secondPeer.Observation)
	require.NoError(t, err)
	var observation claudeResumePeerObservation
	require.NoError(t, json.Unmarshal(data, &observation))
	require.Len(t, observation.Responses, 2)
	require.Contains(t, string(observation.Responses[0]), `"request_id":"late"`)
	require.Contains(t, string(observation.Responses[1]), `"request_id":"permission-reused"`)
}

func TestClaudeFormAnswerOutcomes(t *testing.T) {
	const input = `{"questions":[{"question":"Which format?",` +
		`"header":"Format","options":[{"label":"json","description":"JSON"}],` +
		`"multiSelect":false},{"question":"Which sections?",` +
		`"options":[{"label":"intro"},{"label":"end"}],"multiSelect":true}]}`
	tests := []struct {
		name        string
		response    string
		answer      agent.FormAnswer
		wantOutcome agent.InteractionOutcome
	}{
		{
			name: "accept",
			response: `>{"type":"control_response","response":{"subtype":"success",` +
				`"request_id":"question","response":{"behavior":"allow","updatedInput":` +
				`{"questions":[{"question":"Which format?","header":"Format",` +
				`"options":[{"label":"json","description":"JSON"}],` +
				`"multiSelect":false},{"question":"Which sections?",` +
				`"options":[{"label":"intro"},{"label":"end"}],"multiSelect":true}],` +
				`"answers":{"Which format?":"json",` +
				`"Which sections?":"intro, end"}}}}}`,
			answer: agent.FormAnswer{
				Outcome: agent.FormAccept,
				Content: map[string]any{"answers": map[string]any{
					"Which format?":   "json",
					"Which sections?": []any{"intro", "end"},
				}},
			},
			wantOutcome: agent.InteractionAnswered,
		},
		{
			name: "decline",
			response: `>{"type":"control_response","response":{"subtype":"success",` +
				`"request_id":"question","response":{"behavior":"deny",` +
				`"message":"User declined the questions"}}}`,
			answer:      agent.FormAnswer{Outcome: agent.FormDecline},
			wantOutcome: agent.InteractionCompleted,
		},
		{
			name: "cancel",
			response: `>{"type":"control_response","response":{"subtype":"success",` +
				`"request_id":"question","response":{"behavior":"deny",` +
				`"message":"User canceled the questions"}}}`,
			answer:      agent.FormAnswer{Outcome: agent.FormCancel},
			wantOutcome: agent.InteractionCancelled,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cwd := t.TempDir()
			frames := []string{
				claudeSessionInitFrame(t, "native-form", cwd),
				claudeStartOrSteerFrame(t, "ask"),
				claudeStateFrame("native-form", "running", "2026-11-07T14:20:00Z"),
				claudePermissionRequestFrame(
					"question",
					"AskUserQuestion",
					"question-tool",
					input,
				),
				test.response,
				claudeStateFrame("native-form", "running", "2026-11-07T14:20:03Z"),
			}
			session, stream := openClaudeInteractionSession(
				t,
				ctx,
				cwd,
				"passed",
				agent.ToolOptions{},
				frames...,
			)

			_, err := session.StartOrSteer(ctx, agent.Input{
				Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "ask"}}},
			})
			require.NoError(t, err)
			require.Equal(t, agent.StateRunning, nextStateValue(t, ctx, stream))
			require.Equal(t, agent.StateRequiresAction, nextStateValue(t, ctx, stream))
			snapshot := onlyPendingInteraction(t, session)
			published := nextEvent(t, ctx, stream)
			require.Equal(t, agent.EventInteractionRequested, published.Type())
			require.Equal(t, published, snapshot)
			requested := snapshot.Payload.(agent.InteractionRequestedPayload)
			assert.Equal(t, agent.InteractionForm, requested.Request.Kind)
			assert.Equal(t, "Answer native Claude questions", requested.Request.Message)
			requestedProperties, ok := requested.Request.RequestedSchema["properties"].(map[string]any)
			require.True(t, ok)
			answers, ok := requestedProperties["answers"].(map[string]any)
			require.True(t, ok)
			answerProperties, ok := answers["properties"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, map[string]any{"type": "string"}, answerProperties["Which format?"])
			multiSelectSchema, ok := answerProperties["Which sections?"].(map[string]any)
			require.True(t, ok)
			alternatives, ok := multiSelectSchema["anyOf"].([]any)
			require.True(t, ok)
			assert.Len(t, alternatives, 2)
			assert.Len(t, requested.Request.RequestedSchema["x-claude-questions"], 2)

			if test.answer.Outcome == agent.FormAccept {
				// Display edits must leave the original question and choices on the wire.
				questions, ok := requested.Request.RequestedSchema["x-claude-questions"].([]claude.Question)
				require.True(t, ok)
				questions[0].Question = "Choose an output format"
				questions[0].Options[0].Label = "JSON format"
				alternatives[0].(map[string]any)["type"] = "changed"
				require.Equal(t, published, onlyPendingInteraction(t, session))
				publishedQuestion := published.Payload.(agent.InteractionRequestedPayload).
					Request.RequestedSchema["x-claude-questions"].([]claude.Question)
				publishedQuestion[0].Options[0].Label = "live consumer edit"
				pending := onlyPendingInteraction(t, session).Payload.(agent.InteractionRequestedPayload)
				require.Equal(t, "json", pending.Request.RequestedSchema["x-claude-questions"].([]claude.Question)[0].Options[0].Label)
			}
			receipt, err := session.Answer(ctx, requested.Interaction, test.answer)
			require.NoError(t, err)
			assert.Equal(t, requested.Interaction, receipt.Interaction)
			require.NotNil(t, receipt.Acceptance.Sent)
			assert.True(t, *receipt.Acceptance.Sent)

			closed := nextClaudeInteractionClosed(t, ctx, stream)
			assert.Equal(t, requested.Interaction, closed.Interaction)
			assert.Equal(t, test.wantOutcome, closed.Outcome)
			assert.Equal(t, "native_state_advanced", closed.Reason)
			require.Equal(t, agent.StateRunning, nextStateValue(t, ctx, stream))

			require.NoError(t, session.Close(ctx))
			_, err = stream.Next(ctx)
			require.ErrorIs(t, err, io.EOF)
		})
	}
}

func TestClaudeFormRejectsMalformedAnswersBeforeWrite(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	const input = `{"questions":[{"question":"Which format?",` +
		`"options":[{"label":"json"},{"label":"yaml"}]},{"question":"Which formats?",` +
		`"options":[{"label":"json"},{"label":"yaml"}],"multiSelect":true}]}`
	frames := []string{
		claudeSessionInitFrame(t, "native-form-invalid", cwd),
		claudeStartOrSteerFrame(t, "ask"),
		claudeStateFrame("native-form-invalid", "running", "2026-11-07T14:30:00Z"),
		claudePermissionRequestFrame(
			"question-invalid",
			"AskUserQuestion",
			"question-tool",
			input,
		),
		`>{"type":"control_response","response":{"subtype":"success",` +
			`"request_id":"question-invalid","response":{"behavior":"allow",` +
			`"updatedInput":{"questions":[{"question":"Which format?",` +
			`"options":[{"label":"json"},{"label":"yaml"}]},{"question":"Which formats?",` +
			`"options":[{"label":"json"},{"label":"yaml"}],"multiSelect":true}],` +
			`"answers":{"Which format?":"json",` +
			`"Which formats?":"json, yaml"}}}}}`,
		claudeStateFrame("native-form-invalid", "running", "2026-11-07T14:30:03Z"),
	}
	session, stream := openClaudeInteractionSession(
		t,
		ctx,
		cwd,
		"passed",
		agent.ToolOptions{},
		frames...,
	)

	_, err := session.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "ask"}}},
	})
	require.NoError(t, err)
	require.Equal(t, agent.StateRunning, nextStateValue(t, ctx, stream))
	require.Equal(t, agent.StateRequiresAction, nextStateValue(t, ctx, stream))
	requested := nextClaudeInteractionRequested(t, ctx, stream)

	tests := []struct {
		name   string
		answer agent.Answer
		code   agent.ErrorCode
		reason string
	}{
		{
			name: "wrong kind",
			answer: agent.PermissionAnswer{
				Outcome:  agent.PermissionSelected,
				OptionID: "allow-once",
			},
			code: agent.ErrorInvalidArgument,
		},
		{
			name:   "missing answers",
			answer: agent.FormAnswer{Outcome: agent.FormAccept, Content: map[string]any{}},
			code:   agent.ErrorInvalidArgument,
		},
		{
			name: "unknown question",
			answer: agent.FormAnswer{
				Outcome: agent.FormAccept,
				Content: map[string]any{"answers": map[string]any{
					"Other?": "json",
				}},
			},
			code:   agent.ErrorInvalidArgument,
			reason: agent.ErrorReasonUnknownFormQuestion,
		},
		{
			name: "array for single select",
			answer: agent.FormAnswer{
				Outcome: agent.FormAccept,
				Content: map[string]any{"answers": map[string]any{
					"Which format?": []any{"json", "yaml"},
				}},
			},
			code:   agent.ErrorInvalidArgument,
			reason: agent.ErrorReasonInvalidFormAnswer,
		},
		{
			name: "non-string multi select label",
			answer: agent.FormAnswer{
				Outcome: agent.FormAccept,
				Content: map[string]any{"answers": map[string]any{
					"Which formats?": []any{"json", 1},
				}},
			},
			code:   agent.ErrorInvalidArgument,
			reason: agent.ErrorReasonInvalidFormAnswer,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := session.Answer(ctx, requested.Interaction, test.answer)
			require.Error(t, err)
			assert.Equal(t, test.code, agent.CodeOf(err))
			if test.reason != "" {
				var classified *agent.Error
				require.ErrorAs(t, err, &classified)
				assert.Equal(t, test.reason, classified.Reason)
			}
		})
	}

	receipt, err := session.Answer(ctx, requested.Interaction, agent.FormAnswer{
		Outcome: agent.FormAccept,
		Content: map[string]any{"answers": map[string]any{
			"Which format?":  "json",
			"Which formats?": []any{"json", "yaml"},
		}},
	})
	require.NoError(t, err)
	require.NotNil(t, receipt.Acceptance.Sent)
	assert.True(t, *receipt.Acceptance.Sent)

	closed := nextClaudeInteractionClosed(t, ctx, stream)
	assert.Equal(t, agent.InteractionAnswered, closed.Outcome)
	assert.Equal(t, "native_state_advanced", closed.Reason)
	require.Equal(t, agent.StateRunning, nextStateValue(t, ctx, stream))

	require.NoError(t, session.Close(ctx))
	_, err = stream.Next(ctx)
	require.ErrorIs(t, err, io.EOF)
}

func TestClaudeDisabledQuestionsRejectNativeForm(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	frames := []string{
		claudeSessionInitFrame(t, "native-form-disabled", cwd),
		claudeStartOrSteerFrame(t, "ask"),
		claudeStateFrame("native-form-disabled", "running", "2026-11-07T14:40:00Z"),
		claudePermissionRequestFrame(
			"question-disabled",
			"AskUserQuestion",
			"question-tool",
			`{"questions":[{"question":"Which format?","options":[{"label":"json"}]}]}`,
		),
		`>{"type":"control_response","response":{"subtype":"success",` +
			`"request_id":"question-disabled","response":{"behavior":"deny",` +
			`"message":"AskUserQuestion is disabled for this session"}}}`,
	}
	disabled := false
	session, stream := openClaudeInteractionSession(
		t,
		ctx,
		cwd,
		"passed",
		agent.ToolOptions{Elicitation: &disabled},
		frames...,
	)

	assert.False(t, session.EffectiveTools().Elicitation)
	assert.True(t, session.Capabilities().Supports(agent.CapabilityElicitationForm))
	assert.False(t, session.Capabilities().Supports(agent.CapabilityToolElicitation))
	_, err := session.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "ask"}}},
	})
	require.NoError(t, err)
	require.Equal(t, agent.StateRunning, nextStateValue(t, ctx, stream))

	gap := nextEvent(t, ctx, stream)
	assert.Equal(t, agent.EventSessionError, gap.Type())
	assert.Equal(t, agent.SessionErrorPayload{
		Message: "Claude questions are disabled for this session",
		Reason:  agent.ErrorReasonElicitationToolDisabled,
	}, gap.Payload)
	assert.Equal(t, true, requireClaudeMeta(t, gap)["requestRejected"])

	require.NoError(t, session.Close(ctx))
	_, err = stream.Next(ctx)
	require.ErrorIs(t, err, io.EOF)
}

func TestClaudeNativeCancelAndSessionCloseInvalidateInteraction(t *testing.T) {
	tests := []struct {
		name       string
		cancel     string
		closeFirst bool
		reason     string
		report     string
	}{
		{
			name:   "native cancel",
			cancel: `<{"type":"control_cancel_request","request_id":"permission-pending"}`,
			reason: "native_cancel",
			report: "passed",
		},
		{
			name:       "session close",
			closeFirst: true,
			reason:     agent.ErrorReasonSessionClosed,
			report:     "failed",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cwd := t.TempDir()
			frames := []string{
				claudeSessionInitFrame(t, "native-pending", cwd),
				claudeStartOrSteerFrame(t, "run"),
				claudeStateFrame("native-pending", "running", "2026-11-07T14:50:00Z"),
				claudePermissionRequestFrame(
					"permission-pending",
					"Read",
					"read-tool",
					`{"file_path":"a.txt"}`,
				),
			}
			if test.cancel != "" {
				frames = append(frames, test.cancel)
			}
			if test.closeFirst {
				// Keep the peer waiting on the client answer. Close ends stdin,
				// so the peer cannot fail before the explicit close begins.
				frames = append(frames,
					`>{"type":"control_response","response":{"subtype":"success",`+
						`"request_id":"permission-pending","response":{"behavior":"allow",`+
						`"updatedInput":{"file_path":"a.txt"}}}}`,
				)
			}
			var opts claudeTestStreamOptions
			var releaseInput func()
			if !test.closeFirst {
				opts, releaseInput = holdClaudeInput()
				defer releaseInput()
			}
			session, stream := openClaudeInteractionSessionWithStreamOptions(
				t,
				ctx,
				cwd,
				test.report,
				agent.ToolOptions{}, opts,
				frames...,
			)

			_, err := session.StartOrSteer(ctx, agent.Input{
				Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "run"}}},
			})
			require.NoError(t, err)
			running := nextClaudeStateUpdate(t, ctx, stream)
			assert.Equal(t, agent.StateRunning, running.State)
			requiresAction := nextClaudeStateUpdate(t, ctx, stream)
			assert.Equal(t, agent.StateRunning, requiresAction.PreviousState)
			assert.Equal(t, agent.StateRequiresAction, requiresAction.State)
			requested := nextClaudeInteractionRequested(t, ctx, stream)

			if test.closeFirst {
				err := session.Close(ctx)
				require.Error(t, err)
				assert.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
			}
			closed := nextClaudeInteractionClosed(t, ctx, stream)
			assert.Equal(t, requested.Interaction, closed.Interaction)
			assert.Equal(t, agent.InteractionCancelled, closed.Outcome)
			assert.Equal(t, test.reason, closed.Reason)

			_, err = session.Answer(ctx, requested.Interaction, agent.PermissionAnswer{
				Outcome:  agent.PermissionSelected,
				OptionID: "allow-once",
			})
			require.Error(t, err)
			if test.closeFirst {
				assert.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
			} else {
				assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
				releaseInput()
				require.NoError(t, session.Close(ctx))
			}
			_, err = stream.Next(ctx)
			if test.closeFirst {
				assert.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
				assert.Same(t, session.Wait(ctx), err)
				requireAgentErrorReason(t, err, agent.ErrorReasonSessionTerminated)
			} else {
				require.ErrorIs(t, err, io.EOF)
			}
		})
	}
}

func TestClaudeInterruptTargetsActiveSubmissionAndClearsOnIdle(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	frames := []string{
		claudeSessionInitFrame(t, "native-interrupt", cwd),
		claudeStartOrSteerFrame(t, "run"),
		claudeStateFrame("native-interrupt", "running", "2026-11-07T15:00:00Z"),
		`>{"type":"control_request","request_id":"go_1","request":{"subtype":"interrupt"}}`,
		`<{"type":"control_response","response":{"subtype":"success",` +
			`"request_id":"go_1","response":{}}}`,
		claudeStateFrame("native-interrupt", "idle", "2026-11-07T15:00:03Z"),
	}
	streamOpts, releaseInput := holdClaudeInput()
	defer releaseInput()
	session, stream := openClaudeInteractionSessionWithStreamOptions(
		t,
		ctx,
		cwd,
		"passed",
		agent.ToolOptions{},
		streamOpts,
		frames...,
	)

	submitted, err := session.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "run"}}},
	})
	require.NoError(t, err)
	require.Equal(t, agent.InputApplied, submitted.Result)
	require.Equal(t, agent.StateRunning, nextStateValue(t, ctx, stream))

	receipt, err := session.Interrupt(ctx, agent.InterruptOptions{})
	require.NoError(t, err)
	assert.Equal(t, agent.InterruptAcknowledged, receipt.Result)

	require.Equal(t, agent.StateIdle, nextStateValue(t, ctx, stream))
	noWork, err := session.Interrupt(ctx, agent.InterruptOptions{})
	require.NoError(t, err)
	assert.Equal(t, agent.InterruptReceipt{Result: agent.InterruptNoActiveWork, Acceptance: agent.Acceptance{Sent: new(false)}}, noWork)

	releaseInput()
	require.NoError(t, session.Close(ctx))
	_, err = stream.Next(ctx)
	require.ErrorIs(t, err, io.EOF)
}

func TestClaudeInterruptAfterWriteReportsUnknownOutcome(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	frames := []string{
		claudeSessionInitFrame(t, "native-interrupt-unknown", cwd),
		claudeStartOrSteerFrame(t, "run"),
		claudeStateFrame("native-interrupt-unknown", "running", "2026-11-07T15:10:00Z"),
		`>{"type":"control_request","request_id":"go_1","request":{"subtype":"interrupt"}}`,
		`!`,
	}
	session, stream := openClaudeInteractionSession(
		t,
		ctx,
		cwd,
		"failed",
		agent.ToolOptions{},
		frames...,
	)

	_, err := session.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "run"}}},
	})
	require.NoError(t, err)
	require.Equal(t, agent.StateRunning, nextStateValue(t, ctx, stream))

	receipt, err := session.Interrupt(ctx, agent.InterruptOptions{})
	require.Error(t, err)
	assert.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(err))
	assert.Equal(t, agent.Acceptance{Sent: new(true)}, receipt.Acceptance)

	_ = session.Wait(ctx)
	require.NoError(t, ctx.Err())
}

func holdClaudeInput() (claudeTestStreamOptions, func()) {
	release := make(chan struct{})
	return claudeTestStreamOptions{closeInputAfter: release}, sync.OnceFunc(func() { close(release) })
}

func openClaudeInteractionSession(
	t *testing.T,
	ctx context.Context,
	cwd string,
	wantStatus string,
	tools agent.ToolOptions,
	frames ...string,
) (agent.Session, agent.EventStream) {
	t.Helper()
	return openClaudeInteractionSessionWithHook(
		t,
		ctx,
		cwd,
		wantStatus,
		tools,
		nil,
		frames...,
	)
}

func openClaudeInteractionSessionWithHook(
	t *testing.T,
	ctx context.Context,
	cwd string,
	wantStatus string,
	tools agent.ToolOptions,
	hook claudeTestStreamHook,
	frames ...string,
) (agent.Session, agent.EventStream) {
	t.Helper()
	streamOpts := claudeTestStreamOptions{transport: hook}
	return openClaudeInteractionSessionWithStreamOptions(t, ctx, cwd, wantStatus, tools, streamOpts, frames...)
}

func openClaudeInteractionSessionWithStreamOptions(
	t *testing.T,
	ctx context.Context,
	cwd string,
	wantStatus string,
	tools agent.ToolOptions,
	streamOpts claudeTestStreamOptions,
	frames ...string,
) (agent.Session, agent.EventStream) {
	t.Helper()
	all := append([]string(nil), mockClaudeInit...)
	all = append(all, frames...)
	peerSession := prepareClaudePeer(t, wantStatus, all...)
	provider := newTestClaudeProviderWithStreamOptions(
		t,
		agentclaude.Config{},
		nil,
		streamOpts,
		peerSession,
	)
	t.Cleanup(func() {
		assert.NoError(t, provider.Stop(context.Background()))
	})

	_, err := provider.Start(ctx)
	require.NoError(t, err)
	session, err := provider.Open(ctx, agent.OpenOptions{
		Cwd:   cwd,
		Tools: tools,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = session.Close(context.Background())
	})
	stream, err := session.Events()
	require.NoError(t, err)
	return session, stream
}

func claudeSessionInitFrame(t *testing.T, sessionID, cwd string) string {
	t.Helper()
	return `<{"type":"system","subtype":"init","session_id":"` + sessionID +
		`","cwd":` + jsonString(t, cwd) +
		`,"claude_code_version":"2.1.341"}`
}

func claudeStateFrame(sessionID, state, at string) string {
	return `<{"type":"system","subtype":"session_state_changed","session_id":"` +
		sessionID + `","state":"` + state + `","timestamp":"` + at + `"}`
}

func claudePermissionRequestFrame(
	requestID string,
	toolName string,
	toolUseID string,
	input string,
) string {
	toolID := ""
	if toolUseID != "" {
		toolID = `,"tool_use_id":"` + toolUseID + `"`
	}
	return `<{"type":"control_request","request_id":"` + requestID +
		`","request":{"subtype":"can_use_tool","tool_name":"` + toolName + `"` +
		toolID + `,"title":"Read file","input":` + input + `}}`
}

func nextClaudeInteractionRequested(
	t *testing.T,
	ctx context.Context,
	stream agent.EventStream,
) agent.InteractionRequestedPayload {
	t.Helper()
	event := nextEvent(t, ctx, stream)
	require.Equal(t, agent.EventInteractionRequested, event.Type())
	payload, ok := event.Payload.(agent.InteractionRequestedPayload)
	require.True(t, ok)
	return payload
}

func nextClaudeInteractionClosed(
	t *testing.T,
	ctx context.Context,
	stream agent.EventStream,
) agent.InteractionClosedPayload {
	t.Helper()
	event := nextEvent(t, ctx, stream)
	require.Equal(t, agent.EventInteractionClosed, event.Type())
	payload, ok := event.Payload.(agent.InteractionClosedPayload)
	require.True(t, ok)
	return payload
}

func nextStateValue(
	t *testing.T,
	ctx context.Context,
	stream agent.EventStream,
) agent.SessionState {
	t.Helper()
	payload := nextClaudeStateUpdate(t, ctx, stream)
	return payload.State
}

func nextClaudeStateUpdate(
	t *testing.T,
	ctx context.Context,
	stream agent.EventStream,
) agent.StateUpdatePayload {
	t.Helper()
	event := nextEvent(t, ctx, stream)
	require.Equalf(
		t,
		agent.EventSessionStateUpdate,
		event.Type(),
		"unexpected event: %#v",
		event,
	)
	payload, ok := event.Payload.(agent.StateUpdatePayload)
	require.True(t, ok)
	return payload
}

func pendingInteractionEvents(t *testing.T, session agent.Session) []agent.Event {
	t.Helper()
	reader, ok := session.(agent.PendingInteractionReader)
	require.True(t, ok)
	events, err := reader.PendingInteractions()
	require.NoError(t, err)
	return events
}

func onlyPendingInteraction(t *testing.T, session agent.Session) agent.Event {
	t.Helper()
	events := pendingInteractionEvents(t, session)
	require.Len(t, events, 1)
	return events[0]
}
