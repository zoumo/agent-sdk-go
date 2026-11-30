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

// ResumeWithReplay resumes the exact saved session and binds a single read
// of the active branch to its existing RPC connection.
func (p *Core) ResumeWithReplay(ctx context.Context, options agent.ResumeOptions) (agent.Session, agent.HistoryReader, error) {
	native, err := json.Marshal(struct {
		SessionID string `json:"sessionId"`
		Cwd       string `json:"cwd"`
	}{options.SessionID, options.Cwd})
	if err != nil {
		return nil, nil, err
	}
	s, err := p.resume(ctx, options, SessionOptions{})
	if err != nil {
		return nil, nil, err
	}
	source := agent.HistorySource{SessionID: s.ID(), Scope: agent.HistoryActiveBranch, Native: native}
	return s, historyreader.New(source, s.requireOpen, s.readHistory), nil
}

// Both the base session and its optional injection wrapper read from the same
// native connection. The caller retains the session's normal capabilities.
type attachedSession interface {
	agent.Session
	requireOpen() error
	readHistory(context.Context, historyreader.Consume) (agent.HistoryResult, error)
}

func (s *session) requireOpen() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return closedError()
	}
	return nil
}

func (s *session) readHistory(ctx context.Context, consume historyreader.Consume) (agent.HistoryResult, error) {
	page, err := s.native.Entries(ctx, "")
	if err != nil {
		if ctx.Err() != nil {
			return agent.HistoryResult{}, ctx.Err()
		}
		return agent.HistoryResult{}, err
	}
	branch, err := activeBranch(ctx, page)
	if err != nil {
		return agent.HistoryResult{}, err
	}
	result := agent.HistoryResult{Verification: "get_entries_parent_chain", Meta: map[string]any{"atomic": false, "leafId": nil}}
	if page.LeafID != nil {
		result.Meta["leafId"] = *page.LeafID
	}
	calls := make(historyCalls)
	var controls []json.RawMessage
	for _, e := range branch {
		if err := ctx.Err(); err != nil {
			return agent.HistoryResult{}, err
		}
		switch e.Type {
		case "compaction", "branch_summary", "context_edit", "custom", "usage", "label", "session_info", "thinking_level_change", "model_change":
			controls = append(controls, e.Raw)
		case "message":
			var entry struct{ Message historyMessage }
			if err := json.Unmarshal(e.Raw, &entry); err != nil {
				return agent.HistoryResult{}, err
			}
			if entry.Message.Role == "system" {
				controls = append(controls, e.Raw)
				continue
			}
			if err := entry.Message.deliver(ctx, e, calls, consume); err != nil {
				return agent.HistoryResult{}, err
			}
		default:
			return agent.HistoryResult{}, fmt.Errorf("pi: unsupported history entry %q at %q", e.Type, e.ID)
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
