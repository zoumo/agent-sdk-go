package agentclaude_test

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	"github.com/zoumo/agent-sdk-go/client/claude"
)

func TestStartOrSteerRejectsOversizedFrameBeforeWrite(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	session, stream := openClaudeInteractionSession(t, ctx, cwd, "passed", agent.ToolOptions{},
		claudeSessionInitFrame(t, "native-start", cwd), claudeSubmissionFrame(t, 2, "retry"),
		claudeStateFrame("native-start", "idle", "2026-11-09T10:00:01Z"))
	receipt, err := session.StartOrSteer(ctx, claudeTextInput(strings.Repeat("<", 1<<20)))
	require.ErrorIs(t, err, claude.ErrResourceLimit)
	assert.Equal(t, agent.InputReceipt{Result: agent.InputNotApplied, Acceptance: agent.Acceptance{Sent: new(false)}}, receipt)
	retry, err := session.StartOrSteer(ctx, claudeTextInput("retry"))
	require.NoError(t, err)
	assert.Equal(t, agent.InputAppliedBestEffort, retry.Result)
	idle := nextEvent(t, ctx, stream)
	assert.Equal(t, agent.StateIdle, idle.Payload.(agent.StateUpdatePayload).State)
	assert.Equal(t, &agent.WorkEvidence{ID: retry.WorkID, Status: agent.WorkInactive}, idle.Work)
}

func TestStartOrSteerWritesBestEffortWhenIdle(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	frames := []string{
		claudeSessionInitFrame(t, "native-start", cwd),
		claudeStartOrSteerFrame(t, "nudge"),
		claudeStateFrame("native-start", "running", "2026-11-09T10:00:00Z"),
		claudeStateFrame("native-start", "idle", "2026-11-09T10:00:01Z"),
	}
	session, stream := openClaudeInteractionSession(
		t,
		ctx,
		cwd,
		"passed",
		agent.ToolOptions{},
		frames...,
	)

	receipt, err := session.StartOrSteer(ctx, claudeTextInput("nudge"))
	require.NoError(t, err)
	assert.Equal(t, agent.InputAppliedBestEffort, receipt.Result)
	assert.NotEmpty(t, receipt.Submission)
	require.NotNil(t, receipt.Acceptance.Sent)
	assert.True(t, *receipt.Acceptance.Sent)
	assert.Nil(t, receipt.Acceptance.NativeAccepted)
	assert.Nil(t, receipt.Acceptance.NativeRecorded)

	require.Equal(t, agent.StateRunning, nextStateValue(t, ctx, stream))
	require.Equal(t, agent.StateIdle, nextStateValue(t, ctx, stream))
}

func TestInjectAndStartOrSteerSendStructuredInputInOrder(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	content := `[{"type":"text","text":"before"},` +
		`{"type":"text","text":"https://example.test/guides%2Fsetup?q=one#start"},` +
		`{"type":"text","text":"file:///notes"},` +
		`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"aGk="}},` +
		`{"type":"document","source":{"type":"text","media_type":"text/plain","data":"document body"}},` +
		`{"type":"document","source":{"type":"base64","media_type":"application/pdf","data":"aGk="}},` +
		`{"type":"image","source":{"type":"url","url":"https://example.test/image.png"}},` +
		`{"type":"document","source":{"type":"url","url":"https://example.test/document.pdf"},"title":"Report","context":"Quarterly figures"},` +
		`{"type":"text","text":"http://example.test/docs"},` +
		`{"type":"text","text":"after"}]`
	frames := []string{
		claudeSessionInitFrame(t, "native-structured", cwd),
		`>{"message":{"role":"user","content":` + content +
			`},"parent_tool_use_id":null,"session_id":"","shouldQuery":false,"type":"user"}`,
		`<{"type":"result","subtype":"success","session_id":"native-structured","num_turns":0,"is_error":false,"result":""}`,
		`>{"message":{"role":"user","content":` + content +
			`},"parent_tool_use_id":null,"priority":"next","session_id":"","shouldQuery":true,"type":"user","uuid":` +
			jsonString(t, claudeFixtureSubmissionID(1)) + `}`,
		claudeStateFrame("native-structured", "running", "2026-11-09T10:00:00Z"),
		claudeStateFrame("native-structured", "idle", "2026-11-09T10:00:01Z"),
	}
	session, stream := openClaudeInteractionSession(t, ctx, cwd, "passed", agent.ToolOptions{}, frames...)
	require.Eventually(t, func() bool {
		return agentclaude.InjectSupportedForTest(session)
	}, 3*time.Second, time.Millisecond)
	injector := session.(agent.Injector)
	assert.True(t, session.Capabilities().Supports(agent.CapabilityPromptImage))
	assert.True(t, session.Capabilities().Supports(agent.CapabilityPromptResource))
	assert.True(t, session.Capabilities().Supports(agent.CapabilityPromptResourceLink))
	assert.False(t, session.Capabilities().Supports(agent.CapabilityPromptAudio))

	imageMIME, pdfMIME := "image/png", "application/pdf"
	htmlMIME, zipMIME := "text/html; charset=utf-8", "application/zip"
	for _, link := range []*agent.ContentBlockResourceLink{
		{URI: "file:///report.pdf", Name: "local report", MIMEType: &pdfMIME},
		{URI: "https://example.test/archive.zip", Name: "archive", MIMEType: &zipMIME},
	} {
		blocked := agent.Input{Content: []agent.ContentBlock{
			{Text: &agent.ContentBlockText{Text: "must not be sent"}},
			{ResourceLink: link},
		}}
		_, err := session.StartOrSteer(ctx, blocked)
		require.Error(t, err, "URI %s", link.URI)
		assert.Equal(t, agent.ErrorUnsupported, agent.CodeOf(err))
		rejected, err := injector.Inject(ctx, blocked)
		require.Error(t, err, "URI %s", link.URI)
		assert.Equal(t, agent.ErrorUnsupported, agent.CodeOf(err))
		assert.Equal(t, agent.Acceptance{Sent: new(false)}, rejected.Acceptance)
	}

	body, pdf, description := "document body", "aGk=", "Quarterly figures"
	prompt := agent.Input{Content: []agent.ContentBlock{
		{Text: &agent.ContentBlockText{Text: "before"}},
		{ResourceLink: &agent.ContentBlockResourceLink{
			URI: "https://example.test/guides%2Fsetup?q=one#start", Name: "setup",
		}},
		{ResourceLink: &agent.ContentBlockResourceLink{URI: "file:///notes", Name: "notes"}},
		{Image: &agent.ContentBlockImage{Data: "aG\r\nk=", MIMEType: imageMIME}},
		{EmbeddedResource: &agent.ContentBlockEmbeddedResource{Resource: agent.EmbeddedResource{URI: "file:///note.txt", Text: &body}}},
		{EmbeddedResource: &agent.ContentBlockEmbeddedResource{Resource: agent.EmbeddedResource{URI: "file:///report.pdf", MIMEType: &pdfMIME, Blob: &pdf}}},
		{ResourceLink: &agent.ContentBlockResourceLink{
			URI: "https://example.test/image.png", Name: "Image", MIMEType: &imageMIME,
		}},
		{ResourceLink: &agent.ContentBlockResourceLink{
			URI: "https://example.test/document.pdf", Name: "Report", MIMEType: &pdfMIME, Description: &description,
		}},
		{ResourceLink: &agent.ContentBlockResourceLink{
			URI: "http://example.test/docs", Name: "docs", MIMEType: &htmlMIME,
		}},
		{Text: &agent.ContentBlockText{Text: "after"}},
	}}
	injected, err := injector.Inject(ctx, prompt)
	require.NoError(t, err)
	assert.Equal(t, agent.Acceptance{Sent: new(true)}, injected.Acceptance)
	interrupted, err := session.Interrupt(ctx, agent.InterruptOptions{})
	require.NoError(t, err)
	assert.Equal(t, agent.InterruptNoActiveWork, interrupted.Result)
	receipt, err := session.StartOrSteer(ctx, prompt)
	require.NoError(t, err)
	assert.Equal(t, agent.InputAppliedBestEffort, receipt.Result)
	assert.Equal(t, claudeFixtureSubmissionID(1), receipt.Submission)
	require.Equal(t, agent.StateRunning, nextStateValue(t, ctx, stream))
	require.Equal(t, agent.StateIdle, nextStateValue(t, ctx, stream))
}

func TestStartOrSteerWritesBestEffortWhileBusy(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	frames := []string{
		claudeSessionInitFrame(t, "native-busy", cwd),
		claudeStartOrSteerFrame(t, "first"),
		claudeStateFrame("native-busy", "running", "2026-11-09T10:10:00Z"),
		claudeSubmissionFrame(t, 2, "second"),
		claudeStateFrame("native-busy", "idle", "2026-11-09T10:10:01Z"),
	}
	session, stream := openClaudeInteractionSession(
		t,
		ctx,
		cwd,
		"passed",
		agent.ToolOptions{},
		frames...,
	)

	first, err := session.StartOrSteer(ctx, claudeTextInput("first"))
	require.NoError(t, err)
	require.Equal(t, agent.InputAppliedBestEffort, first.Result)
	require.Equal(t, agent.StateRunning, nextStateValue(t, ctx, stream))

	second, err := session.StartOrSteer(ctx, claudeTextInput("second"))
	require.NoError(t, err)
	assert.Equal(t, agent.InputAppliedBestEffort, second.Result)
	assert.NotEmpty(t, second.Submission)
	assert.NotEqual(t, first.Submission, second.Submission)
	require.NotNil(t, second.Acceptance.Sent)
	assert.True(t, *second.Acceptance.Sent)
	assert.Nil(t, second.Acceptance.NativeAccepted)

	require.Equal(t, agent.StateIdle, nextStateValue(t, ctx, stream))
}

func TestStartOrSteerInterruptTargetsSubmissionAfterRunningState(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	frames := []string{
		claudeSessionInitFrame(t, "native-start-interrupt", cwd),
		claudeStartOrSteerFrame(t, "nudge"),
		claudeStateFrame("native-start-interrupt", "running", "2026-11-09T10:30:00Z"),
		`>{"type":"control_request","request_id":"go_1","request":{"subtype":"interrupt"}}`,
		`<{"type":"control_response","response":{"subtype":"success",` +
			`"request_id":"go_1","response":{}}}`,
		claudeStateFrame("native-start-interrupt", "idle", "2026-11-09T10:30:01Z"),
	}
	session, stream := openClaudeInteractionSession(
		t,
		ctx,
		cwd,
		"passed",
		agent.ToolOptions{},
		frames...,
	)

	submitted, err := session.StartOrSteer(ctx, claudeTextInput("nudge"))
	require.NoError(t, err)
	require.Equal(t, agent.InputAppliedBestEffort, submitted.Result)
	require.NotEmpty(t, submitted.Submission)
	require.Nil(t, submitted.Acceptance.NativeAccepted)
	require.Equal(t, agent.StateRunning, nextStateValue(t, ctx, stream))

	receipt, err := session.Interrupt(ctx, agent.InterruptOptions{})
	require.NoError(t, err)
	assert.Equal(t, submitted.Submission, receipt.Target)
	assert.Equal(t, agent.InterruptAcknowledged, receipt.Result)

	require.Equal(t, agent.StateIdle, nextStateValue(t, ctx, stream))
	noWork, err := session.Interrupt(ctx, agent.InterruptOptions{})
	require.NoError(t, err)
	assert.Equal(t, agent.InterruptReceipt{Result: agent.InterruptNoActiveWork, Acceptance: agent.Acceptance{Sent: new(false)}}, noWork)

	require.NoError(t, session.Close(ctx))
	_, err = stream.Next(ctx)
	require.ErrorIs(t, err, io.EOF)
}

func TestStartOrSteerPreservesExistingInterruptTarget(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	frames := []string{
		claudeSessionInitFrame(t, "native-start-existing", cwd),
		claudeStartOrSteerFrame(t, "first"),
		claudeStateFrame("native-start-existing", "running", "2026-11-09T10:40:00Z"),
		claudeSubmissionFrame(t, 2, "second"),
		`>{"type":"control_request","request_id":"go_1","request":{"subtype":"interrupt"}}`,
		`<{"type":"control_response","response":{"subtype":"success",` +
			`"request_id":"go_1","response":{}}}`,
		claudeStateFrame("native-start-existing", "idle", "2026-11-09T10:40:01Z"),
	}
	session, stream := openClaudeInteractionSession(
		t,
		ctx,
		cwd,
		"passed",
		agent.ToolOptions{},
		frames...,
	)

	first, err := session.StartOrSteer(ctx, claudeTextInput("first"))
	require.NoError(t, err)
	require.Equal(t, agent.InputAppliedBestEffort, first.Result)
	require.Equal(t, agent.StateRunning, nextStateValue(t, ctx, stream))

	second, err := session.StartOrSteer(ctx, claudeTextInput("second"))
	require.NoError(t, err)
	require.Equal(t, agent.InputAppliedBestEffort, second.Result)
	require.NotEqual(t, first.Submission, second.Submission)
	require.Equal(t, first.Submission, first.WorkID)
	require.Equal(t, first.WorkID, second.WorkID)

	receipt, err := session.Interrupt(ctx, agent.InterruptOptions{})
	require.NoError(t, err)
	assert.Equal(t, first.Submission, receipt.Target)
	assert.Equal(t, agent.InterruptAcknowledged, receipt.Result)

	idle := nextEvent(t, ctx, stream)
	require.Equal(t, agent.StateIdle, idle.Payload.(agent.StateUpdatePayload).State)
	require.Equal(t, &agent.WorkEvidence{ID: receipt.Target, Status: agent.WorkInactive}, idle.Work)
	require.NoError(t, session.Close(ctx))
	_, err = stream.Next(ctx)
	require.ErrorIs(t, err, io.EOF)
}

func TestStartOrSteerAttributesPermissionBeforeRunningState(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	frames := []string{
		claudeSessionInitFrame(t, "native-start-permission", cwd),
		claudeStartOrSteerFrame(t, "inspect"),
		claudePermissionRequestFrame(
			"permission-start",
			"Read",
			"read-tool",
			`{"file_path":"a.txt"}`,
		),
		`>{"type":"control_response","response":{"subtype":"success",` +
			`"request_id":"permission-start","response":{"behavior":"allow",` +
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

	submitted, err := session.StartOrSteer(ctx, claudeTextInput("inspect"))
	require.NoError(t, err)
	require.Equal(t, agent.InputAppliedBestEffort, submitted.Result)
	require.Equal(t, agent.StateRequiresAction, nextStateValue(t, ctx, stream))

	requested := nextClaudeInteractionRequested(t, ctx, stream)
	assert.Equal(t, agent.InteractionPermission, requested.Request.Kind)
	assert.Equal(t, "read-tool", requested.Request.ToolCallID)

	answered, err := session.Answer(ctx, requested.Interaction, agent.PermissionAnswer{
		Outcome:  agent.PermissionSelected,
		OptionID: "allow-once",
	})
	require.NoError(t, err)
	assert.Equal(t, requested.Interaction, answered.Interaction)
	require.NotNil(t, answered.Acceptance.Sent)
	assert.True(t, *answered.Acceptance.Sent)

	require.NoError(t, session.Close(ctx))
}

func TestStartOrSteerRejectsInvalidInputAndClosedSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	frames := []string{claudeSessionInitFrame(t, "native-invalid", cwd)}
	session, _ := openClaudeInteractionSession(
		t,
		ctx,
		cwd,
		"passed",
		agent.ToolOptions{},
		frames...,
	)

	_, err := session.StartOrSteer(ctx, agent.Input{})
	require.Error(t, err)
	assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))

	require.NoError(t, session.Close(ctx))
	_, err = session.StartOrSteer(ctx, claudeTextInput("after close"))
	require.Error(t, err)
	assert.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
}

func TestStartOrSteerUnknownWriteIsNotRetriedOrQueued(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	frames := append([]string(nil), mockClaudeInit...)
	frames = append(frames,
		claudeSessionInitFrame(t, "native-unknown", cwd),
		claudeStateFrame("native-unknown", "running", "2026-11-09T10:20:00Z"),
	)
	peerSession := prepareClaudePeerWithTiming(
		t,
		"failed",
		10*time.Second,
		map[int]time.Duration{len(frames) - 1: time.Second},
		frames...,
	)
	provider := newTestClaudeProvider(t, peerSession)
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })

	_, err := provider.Start(ctx)
	require.NoError(t, err)
	session, err := provider.Open(ctx, agent.OpenOptions{Cwd: cwd})
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close(context.Background()) })

	// The peer delays its running state for one second. Leave enough time for
	// the 1 MiB frame to encode before testing cancellation during the write;
	// otherwise -race can turn this into a deterministic pre-write failure.
	unknownCtx, stopUnknown := context.WithTimeout(ctx, 2*time.Second)
	defer stopUnknown()
	_, err = session.StartOrSteer(unknownCtx, claudeTextInput(strings.Repeat("x", 1<<20)))
	require.Error(t, err)
	assert.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(err))

	// This peer closes the transport. Wait for the observer to publish the
	// terminal state before checking the closed-session receipt.
	require.Error(t, session.Wait(ctx))
	require.NoError(t, ctx.Err())
	receipt, secondErr := session.StartOrSteer(ctx, claudeTextInput("after disconnect"))
	require.Equal(t, agent.ErrorClosed, agent.CodeOf(secondErr))
	assert.Equal(t, agent.InputReceipt{Result: agent.InputNotApplied, Acceptance: agent.Acceptance{Sent: new(false)}}, receipt)
}

func claudeFixtureSubmissionID(ordinal uint64) string {
	return fmt.Sprintf("00000000-0000-4000-8000-%012x", ordinal)
}

func claudeStartOrSteerFrame(t *testing.T, text string) string {
	t.Helper()
	return claudeSubmissionFrame(t, 1, text)
}

func claudeSubmissionFrame(t *testing.T, ordinal uint64, text string) string {
	t.Helper()
	return `>{"message":{"role":"user","content":` + jsonString(t, text) +
		`},"parent_tool_use_id":null,"priority":"next","session_id":"","shouldQuery":true,"type":"user","uuid":` +
		jsonString(t, claudeFixtureSubmissionID(ordinal)) + `}`
}

func claudeTextInput(text string) agent.Input {
	return agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: text}}},
	}
}
