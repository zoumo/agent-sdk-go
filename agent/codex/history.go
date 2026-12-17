package agentcodex

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/historyreader"
	"github.com/zoumo/agent-sdk-go/client/codex"
	ct "github.com/zoumo/agent-sdk-go/client/codex/types"
)

var _ agent.ReplayCore = (*Core)(nil)

// ResumeWithReplay attaches to the saved main session and delivers its retained
// content before live events in the same stream.
func (p *Core) ResumeWithReplay(ctx context.Context, options agent.ResumeOptions) (agent.ReplaySession, error) {
	if options.PermissionPreset == "" {
		options.PermissionPreset = agent.DefaultPermissionPreset
	}
	var h replayAttachment
	s, err := p.resume(ctx, options, Permissions{}, &h)
	if err != nil {
		return nil, err
	}
	return &replaySession{s}, nil
}

type replaySession struct{ *session }

func (s *replaySession) ReplaySource() agent.HistorySource { return s.stream.ReplaySource() }

// HistorySource is the native evidence in ReplaySession.ReplaySource().Native.
// Thread is the metadata-only read after resume. Callers can save it along
// with their own recovery options without issuing another native request.
type HistorySource struct {
	NativeHome string    `json:"nativeHome"`
	Thread     ct.Thread `json:"thread"`
}

type replayAttachment struct {
	client *codex.Client
	source HistorySource
	cursor ct.Optional[string]
}

func beforeResume(ctx context.Context, c *codex.Client, sessionID, cwd string, h *replayAttachment, requireUnarchived bool) (ct.Thread, error) {
	if h != nil {
		h.client = c
		home := c.ServerInfo().CodexHome
		if !filepath.IsAbs(home) {
			return ct.Thread{}, errors.New("codex: history requires absolute native home")
		}
		h.source.NativeHome = filepath.Clean(home)
	}
	t, err := threadMetadata(ctx, c, sessionID, h != nil)
	if err != nil {
		// Minimal peers may only implement resume. Replay always needs metadata.
		if rpc, ok := errors.AsType[*codex.RPCError](err); h == nil && ok && (rpc.Code == -32601 ||
			rpc.Code == -32600 && strings.HasPrefix(rpc.Message, "Invalid request: unknown variant `thread/read`, expected ")) {
			return ct.Thread{}, nil
		}
		return ct.Thread{}, err
	}
	if h != nil {
		if err := h.verifyThread(t, sessionID, cwd, true); err != nil {
			return ct.Thread{}, err
		}
	}
	restored := t
	if requireUnarchived {
		var archived bool
		archived, err = c.ThreadArchivedForResume(sessionID, t)
		if archived {
			return ct.Thread{}, adapterError(agent.ErrorFailedPrecondition, agent.ErrorReasonSessionArchived, "Codex session is archived", nil)
		}
	} else {
		restored, err = c.UnarchiveThreadForResume(ctx, sessionID, t)
	}
	if err != nil {
		_, err = archiveReceipt("unarchive", err)
		return ct.Thread{}, err
	}
	if h != nil {
		h.source.Thread = restored
	}
	return restored, nil
}

func threadMetadata(ctx context.Context, c *codex.Client, id string, replay bool) (ct.Thread, error) {
	resp, err := c.ReadThread(ctx, ct.ThreadReadParams{ThreadID: id, IncludeTurns: ct.Some(false)})
	if _, rejected := errors.AsType[*codex.RPCError](err); rejected && !replay {
		return ct.Thread{}, nativeOperationError("resume", err)
	}
	return resp.Thread, metadataReadError(err)
}

func metadataReadError(err error) error {
	// A missing read response has no effect on the attachment. Preserve
	// the cause without misclassifying it as an uncertain resume dispatch.
	var call *codex.CallError
	if errors.As(err, &call) {
		err = adapterError(agent.ErrorUnavailable, agent.ErrorReasonForOperation("read_history", "failed"),
			"failed to read Codex thread metadata", call.Cause)
	}
	return err
}

func (h *replayAttachment) verifyThread(t ct.Thread, id, cwd string, before bool) error {
	if t.ID != id || t.SessionID == "" || t.Cwd != cwd || t.Ephemeral || t.ModelProvider == "" || t.CreatedAt <= 0 {
		return errors.New("codex: history source identity mismatch")
	}
	if t.Status.Idle == nil && (!before || t.Status.NotLoaded == nil) {
		return errors.New("codex: history requires a settled thread")
	}
	if t.Source.Value == nil || *t.Source.Value == ct.SessionSourceValueUnknown || t.ParentThreadID.ValueOr("") != "" {
		return errors.New("unsupported Codex history source")
	}
	if path, ok := t.Path.Get(); ok {
		rel, err := filepath.Rel(h.source.NativeHome, path)
		if err != nil || !filepath.IsAbs(path) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return errors.New("codex: history path outside initialized home")
		}
	}
	return nil
}

func (h *replayAttachment) afterResume(ctx context.Context, s *session) error {
	before := h.source.Thread
	resp, ok := s.native.ResumeResponse()
	if !ok || resp.Cwd != before.Cwd {
		return errors.New("missing or conflicting Codex resume evidence")
	}
	if err := h.verifyThread(resp.Thread, before.ID, before.Cwd, false); err != nil {
		return err
	}
	after, err := threadMetadata(ctx, h.client, before.ID, true)
	if err != nil {
		return err
	}
	if !sameResumeThread(before, after) || !sameHistoryThread(resp.Thread, after) {
		return errors.New("resume changed Codex history source")
	}
	h.source.Thread = after
	h.cursor = resp.ItemsBackwardsCursor
	evidence, err := json.Marshal(h.source)
	if err != nil {
		return err
	}
	s.stream.EnableReplay(agent.HistorySource{SessionID: before.ID, Scope: agent.HistoryMainSession, Native: evidence}, historyreader.Events(before.ID, h.read))
	return nil
}

func sameHistoryThread(a, b ct.Thread) bool {
	a.Turns = nil
	b.Turns = nil
	return reflect.DeepEqual(a, b)
}

func sameResumeThread(a, b ct.Thread) bool {
	// Only cold resume may materialize loaded metadata. All other fields,
	// including unknown status metadata, and subsequent reads remain strict.
	if cold := a.Status.NotLoaded; cold != nil && b.Status.Idle != nil {
		if a.UpdatedAt < a.CreatedAt || b.UpdatedAt < a.UpdatedAt {
			return false
		}
		a.UpdatedAt = b.UpdatedAt
		if direct, ok := b.CanAcceptDirectInput.Get(); a.CanAcceptDirectInput.IsNull() && ok && direct {
			a.CanAcceptDirectInput = b.CanAcceptDirectInput
		}
		if loaded, ok := b.Environments.Get(); a.Environments.IsNull() && ok {
			for _, environment := range loaded {
				if len(environment.UnknownFields) != 0 {
					return false
				}
			}
			a.Environments = b.Environments
		}
		// Stored metadata has no live enrollment decision.
		if _, loaded := b.DaybreakProgramPropagationEnrolled.Get(); loaded &&
			(!a.DaybreakProgramPropagationEnrolled.IsSet() || a.DaybreakProgramPropagationEnrolled.IsNull()) {
			a.DaybreakProgramPropagationEnrolled = b.DaybreakProgramPropagationEnrolled
		}
		a.Status = ct.ThreadStatus{Idle: &ct.IdleThreadStatus{Type: ct.IdleThreadStatusTypeIdle, UnknownFields: cold.UnknownFields}}
	}
	return sameHistoryThread(a, b)
}
