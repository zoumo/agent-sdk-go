package agentcodex

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
	ct "github.com/zoumo/agent-sdk-go/client/codex/types"
)

type itemFact struct {
	item string
	kind agent.EventType
}

type turnFacts map[itemFact][sha256.Size]byte

type turnCheckpoint struct {
	current, previous string
	facts             turnFacts
}

type recoveryOverlap struct {
	beforeResume int
	idleFrom     *agent.SessionState
	runningTurn  string
	remaining    int
	candidate    turnCheckpoint
	delivered    map[string]turnFacts
	turns        map[string]bool
}

func (checkpoint *turnCheckpoint) advance(turn string, delivered map[string]turnFacts) {
	if checkpoint.current == turn {
		return
	}
	checkpoint.previous, checkpoint.current = checkpoint.current, turn
	checkpoint.facts = delivered[turn]
	if checkpoint.facts == nil {
		checkpoint.facts = make(turnFacts)
		if delivered != nil {
			delivered[turn] = checkpoint.facts
		}
	}
}

func completeFact(event agent.Event) itemFact {
	switch event.Type() {
	case agent.EventUserMessage, agent.EventAgentMessage, agent.EventAgentThinking,
		agent.EventAgentToolCall, agent.EventAgentToolResult:
		return itemFact{event.ItemID, event.Type()}
	}
	return itemFact{}
}

func (s *session) publishObserved(received codex.Received, events []agent.Event) error {
	source := received.Source
	if s.recovery == nil || source.TurnID == "" || source.ThreadID != "" && source.ThreadID != s.id {
		batch, err := s.observedBatch(received, events)
		if err != nil {
			return err
		}
		return s.pushEvents(batch)
	}
	checkpoint := &s.checkpoint
	if s.overlap.delivered != nil {
		checkpoint = &s.overlap.candidate
	}
	seen := s.overlap.delivered[source.TurnID]
	if source.TurnID == checkpoint.current {
		seen = checkpoint.facts
	}
	filtered := events[:0]
	var changes turnFacts
	var firstBusiness agent.EventType
	for _, event := range events {
		if fact := completeFact(event); fact.item != "" {
			content, err := json.Marshal(event.Payload)
			if err != nil {
				return err
			}
			digest := sha256.Sum256(content)
			previous, ok := changes[fact]
			if !ok {
				previous, ok = seen[fact]
			}
			if ok && previous == digest {
				continue
			}
			if changes == nil {
				changes = make(turnFacts)
			}
			changes[fact] = digest
		}
		if firstBusiness == "" && event.Type() != agent.EventSessionNativeEvent {
			firstBusiness = event.Type()
		}
		filtered = append(filtered, event)
	}
	batch, err := s.observedBatch(received, filtered)
	if err != nil {
		return err
	}
	if accepted, err := s.stream.TryPublishInteractionBatch(batch, &s.mu, s.markAdmitted); err != nil || !accepted {
		return err
	}
	if source.TurnID != checkpoint.current && !s.overlap.turns[source.TurnID] {
		switch firstBusiness {
		case "", agent.EventSessionError:
			return nil
		}
		checkpoint.advance(source.TurnID, s.overlap.delivered)
		seen = checkpoint.facts
	}
	maps.Copy(seen, changes)
	return nil
}

type retainedTurn struct {
	ct.Turn
	method string
}

func (s *session) recoveryTurns(ctx context.Context, client *codex.Client, response ct.ThreadResumeResponse) ([]retainedTurn, error) {
	if s.checkpoint.current == "" {
		return nil, nil
	}
	page, paged := response.InitialTurnsPage.Get()
	if !paged {
		page.Data = response.Thread.Turns
		slices.Reverse(page.Data)
	}
	cursors := historyCursorSet{}
	seen := make(map[string]bool)
	method := "thread/resume"
	var turns []retainedTurn
	for {
		for _, turn := range page.Data {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if turn.ID == "" || seen[turn.ID] || turn.ItemsView.ValueOr(ct.TurnItemsViewFull) != ct.TurnItemsViewFull {
				return nil, errors.New("invalid Codex recovery turn or incomplete item view")
			}
			seen[turn.ID] = true
			if turn.ID == s.checkpoint.previous {
				slices.Reverse(turns)
				return turns, nil
			}
			turns = append(turns, retainedTurn{turn, method})
			if turn.ID == s.checkpoint.current {
				slices.Reverse(turns)
				return turns, nil
			}
		}
		if !paged || page.NextCursor.IsNull() {
			return nil, nil
		}
		cursor, err := cursors.advance(page.NextCursor)
		if err != nil {
			return nil, err
		}
		next, err := client.ListThreadTurns(ctx, ct.ThreadTurnsListParams{
			ThreadID: s.id, Cursor: cursor, SortDirection: ct.Some(ct.SortDirectionDesc), ItemsView: ct.Some(ct.TurnItemsViewFull),
		})
		if err != nil {
			return nil, err
		}
		page.NextCursor = next.NextCursor
		page.Data = make([]ct.Turn, len(next.Data))
		for index, entry := range next.Data {
			page.Data[index] = ct.Turn{ID: entry.ID, Status: entry.Status, Items: entry.Items, ItemsView: entry.ItemsView}
		}
		method = "thread/turns/list"
	}
}

func (s *session) compensate(ctx context.Context, client *codex.Client, response ct.ThreadResumeResponse) error {
	turns, err := s.recoveryTurns(ctx, client, response)
	if err != nil || len(turns) == 0 {
		return err
	}
	s.overlap.turns = make(map[string]bool, len(turns))
	projector := &session{id: s.id}
	for _, turn := range turns {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := client.Err(); err != nil {
			return err
		}
		s.overlap.candidate.advance(turn.ID, s.overlap.delivered)
		s.overlap.turns[turn.ID] = true
		for _, item := range turn.Items {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := client.Err(); err != nil {
				return err
			}
			_, id := threadItemIdentity(item)
			source := ct.EventIdentity{ThreadID: s.id, TurnID: turn.ID, ItemID: id}
			events, err := projector.retainedItem(source, item, turn)
			if err != nil {
				return err
			}
			if err := s.publishObserved(codex.Received{Source: source}, events); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *session) retainedItem(source ct.EventIdentity, item ct.ThreadItem, turn retainedTurn) ([]agent.Event, error) {
	raw, err := json.Marshal(item)
	if err != nil {
		return nil, err
	}
	var timing struct {
		Started   int64 `json:"startedAtMs"`
		Completed int64 `json:"completedAtMs"`
	}
	if err := json.Unmarshal(raw, &timing); err != nil {
		return nil, err
	}
	received := codex.Received{Source: source, Event: &ct.Event{Method: turn.method}}
	if tool, known := unifiedCodexTool(item); known {
		var call []agent.Event
		if item.FunctionCallOutput == nil {
			call, err = s.toolCall(received, timing.Started, tool)
		}
		if err != nil || tool.resultStatus == "in_progress" {
			return call, err
		}
		if turn.Status == ct.TurnStatusInProgress && timing.Completed == 0 {
			if item.ImageView != nil || item.Sleep != nil || item.WebSearch != nil && tool.rawOutput == nil || tool.resultStatus == "unknown" {
				return call, nil
			}
		}
		result, err := s.toolResult(received, timing.Completed, tool)
		return append(call, result...), err
	}
	if turn.Status == ct.TurnStatusInProgress && timing.Completed == 0 && (item.AgentMessage != nil || item.Reasoning != nil) {
		return nil, nil
	}
	received.Event.Data = &ct.ItemCompletedNotification{Item: item, CompletedAtMs: timing.Completed}
	return s.itemCompleted(received)
}
