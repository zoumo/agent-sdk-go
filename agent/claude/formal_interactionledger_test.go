package agentclaude_test

import (
	"bytes"
	"context"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/claude"
)

type ledgerPermissionWriter struct {
	io.WriteCloser
	delivered atomic.Int32
}

func (writer *ledgerPermissionWriter) Write(data []byte) (int, error) {
	written, err := writer.WriteCloser.Write(data)
	if err == nil && written == len(data) && bytes.Contains(data, []byte(`"type":"control_response"`)) {
		writer.delivered.Add(1)
	}
	return written, err
}

func TestFormalInteractionLedgerClaudeIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	gate := newClaudeTestReadGate(`"request_id":"other"`)
	defer gate.release()
	var peer ledgerPermissionWriter
	session, stream := openClaudeInteractionSessionWithHook(t, ctx, cwd, "passed", agent.ToolOptions{},
		func(transport claude.StreamTransport) claude.StreamTransport {
			gate.attach(transport.Reader)
			transport.Reader = gate
			peer.WriteCloser = transport.Writer
			transport.Writer = &peer
			return transport
		},
		claudeSessionInitFrame(t, "ledger", cwd),
		claudeStartOrSteerFrame(t, "run"),
		claudeStateFrame("ledger", "running", "2026-11-11T09:00:00Z"),
		claudePermissionRequestFrame("first", "Read", "read-a", `{"file_path":"a"}`),
		claudePermissionRequestFrame("other", "Read", "read-b", `{"file_path":"b"}`),
		`<{"type":"control_cancel_request","request_id":"first"}`,
		`>{"type":"control_response","response":{"subtype":"success","request_id":"other","response":{"behavior":"allow","updatedInput":{"file_path":"b"}}}}`,
		claudeSubmissionFrame(t, 2, "keep-open"),
	)
	_, err := session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "run"}}}})
	require.NoError(t, err)
	require.Equal(t, agent.StateRunning, nextStateValue(t, ctx, stream))
	require.Equal(t, agent.StateRequiresAction, nextStateValue(t, ctx, stream))
	first := nextClaudeInteractionRequested(t, ctx, stream).Interaction
	other := nextClaudeInteractionRequested(t, ctx, stream).Interaction
	require.NotEqual(t, first, other)
	registered := pendingInteractionEvents(t, session)
	require.Len(t, registered, 2)
	gate.release()
	closed := nextClaudeInteractionClosed(t, ctx, stream)
	require.Equal(t, agent.InteractionClosedPayload{
		Interaction: first, Outcome: agent.InteractionCancelled, Reason: "native_cancel",
	}, closed)
	answer := agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "allow-once"}
	_, err = session.Answer(ctx, first, answer)
	require.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
	requireAgentErrorReason(t, err, "invalid_interaction_ref")
	assert.Equal(t, registered[1:], pendingInteractionEvents(t, session))
	_, err = session.Answer(ctx, other, agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "absent"})
	require.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
	require.Zero(t, peer.delivered.Load())
	receipt, err := session.Answer(ctx, other, answer)
	if agent.CodeOf(err) == agent.ErrorInvalidArgument {
		requireAgentErrorReason(t, err, "invalid_interaction_ref")
		unexpected := nextClaudeInteractionClosed(t, ctx, stream)
		require.Equal(t, other, unexpected.Interaction)
		t.Fatalf("native cancel revoked a different request: peer received=%d closures=2 first=%+v other=%+v",
			peer.delivered.Load(), closed, unexpected)
	}
	require.NoError(t, err)
	require.Equal(t, new(true), receipt.Acceptance.Sent)
	_, err = session.Answer(ctx, other, answer)
	require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))
	_, err = session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "keep-open"}}}})
	require.NoError(t, err)
	require.NoError(t, session.Close(ctx))
	last := nextClaudeInteractionClosed(t, ctx, stream)
	require.Equal(t, agent.InteractionClosedPayload{
		Interaction: other, Outcome: agent.InteractionAnswered, Reason: "session_closed",
	}, last)
	_, err = stream.Next(ctx)
	require.ErrorIs(t, err, io.EOF)
	assert.Equal(t, int32(1), peer.delivered.Load())
	t.Logf("peer received=%d closures=2 first=%+v other=%+v", peer.delivered.Load(), closed, last)
}
