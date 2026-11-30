package agentpi

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/historyreader"
	"github.com/zoumo/agent-sdk-go/client/pi"
)

var _ agent.ReplayCore = (*Core)(nil)

// ResumeWithReplay attaches to the exact saved session and delivers its active
// branch before events from the same RPC connection.
func (p *Core) ResumeWithReplay(ctx context.Context, options agent.ResumeOptions) (agent.ReplaySession, error) {
	native, err := json.Marshal(struct {
		SessionID string `json:"sessionId"`
		Cwd       string `json:"cwd"`
	}{options.SessionID, options.Cwd})
	if err != nil {
		return nil, err
	}
	source := agent.HistorySource{SessionID: options.SessionID, Scope: agent.HistoryActiveBranch, Native: native}
	s, err := p.resume(ctx, options, SessionOptions{}, &source)
	if err != nil {
		return nil, err
	}
	if p.config.EnableInject {
		return &replayInjectSession{&injectSession{s}}, nil
	}
	return &replaySession{s}, nil
}

type replaySession struct{ *session }

func (s *replaySession) ReplaySource() agent.HistorySource { return s.stream.ReplaySource() }

type replayInjectSession struct{ *injectSession }

func (s *replayInjectSession) ReplaySource() agent.HistorySource { return s.stream.ReplaySource() }

func (s *session) readHistory(ctx context.Context, consume historyreader.Consume) (agent.ReplayCompletedPayload, error) {
	page, err := s.native.Entries(ctx, "")
	if err != nil {
		if ctx.Err() != nil {
			return agent.ReplayCompletedPayload{}, ctx.Err()
		}
		return agent.ReplayCompletedPayload{}, err
	}
	branch, err := activeBranch(ctx, page)
	if err != nil {
		return agent.ReplayCompletedPayload{}, err
	}
	result := agent.ReplayCompletedPayload{Verification: "get_entries_parent_chain", Meta: map[string]any{"atomic": false, "leafId": nil}}
	if page.LeafID != nil {
		result.Meta["leafId"] = *page.LeafID
	}
	calls := make(historyCalls)
	var controls []json.RawMessage
	for _, e := range branch {
		if err := ctx.Err(); err != nil {
			return agent.ReplayCompletedPayload{}, err
		}
		switch e.Type {
		case "compaction", "branch_summary", "context_edit", "custom", "usage", "label", "session_info", "thinking_level_change", "model_change":
			controls = append(controls, e.Raw)
		case "message":
			var entry struct{ Message historyMessage }
			if err := json.Unmarshal(e.Raw, &entry); err != nil {
				return agent.ReplayCompletedPayload{}, err
			}
			if entry.Message.Role == "system" {
				controls = append(controls, e.Raw)
				continue
			}
			if err := entry.Message.deliver(ctx, e, calls, consume); err != nil {
				return agent.ReplayCompletedPayload{}, err
			}
		default:
			return agent.ReplayCompletedPayload{}, fmt.Errorf("pi: unsupported history entry %q at %q", e.Type, e.ID)
		}
	}
	if len(controls) != 0 {
		result.Meta["controlRecords"] = controls
	}
	return result, nil
}

// A nil leaf selects no entries, even if an abandoned tree still exists.
func activeBranch(ctx context.Context, page pi.Entries) ([]*pi.Entry, error) {
	if page.LeafID == nil {
		return nil, nil
	}
	byID := make(map[string]*pi.Entry, len(page.Entries))
	for i := range page.Entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		e := &page.Entries[i]
		if _, duplicate := byID[e.ID]; duplicate {
			byID[e.ID] = nil
		} else {
			byID[e.ID] = e
		}
	}
	var branch []*pi.Entry
	for id := page.LeafID; id != nil; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		e := byID[*id]
		if e == nil {
			return nil, fmt.Errorf("pi: missing, ambiguous or cyclic active history entry %q", *id)
		}
		delete(byID, *id)
		if e.ParentID == nil {
			// The native binding exposes nil for both missing and explicit null.
			var root struct{ ParentID json.RawMessage }
			if err := json.Unmarshal(e.Raw, &root); err != nil || string(root.ParentID) != "null" {
				return nil, fmt.Errorf("pi: active history entry %q lacks a root parentId", e.ID)
			}
		}
		branch = append(branch, e)
		id = e.ParentID
	}
	slices.Reverse(branch)
	return branch, nil
}
