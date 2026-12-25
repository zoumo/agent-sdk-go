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
	state        *agent.SessionState
	idleTurn     string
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

// Terminal snapshot changes from this receive join the same batch without
// participating in turn checkpoint selection.
func (s *session) publishObserved(received codex.Received, events []agent.Event, lateCompletion bool, terminalEvents ...agent.Event) error {
	source := received.Source
	if s.recovery == nil || source.TurnID == "" || source.ThreadID != "" && source.ThreadID != s.id {
		batch, err := s.observedBatch(received, append(events, terminalEvents...))
		if err != nil {
			return err
		}
		return s.publishObservedBatch(source, batch)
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
	if len(filtered) == 0 {
		s.recordObservedCommand(source, events)
	}
	batch, err := s.observedBatch(received, append(filtered, terminalEvents...))
	if err != nil {
		return err
	}
	if accepted, err := s.stream.TryPublishInteractionBatch(batch, &s.mu, s.interactions.Publish); err != nil || !accepted {
		return err
	}
	s.recordObservedCommand(source, batch)
	if source.TurnID != checkpoint.current && !s.overlap.turns[source.TurnID] {
		s.mu.Lock()
		active := s.mainTurn.activeTurnID()
		entry, retired := s.mainTurn.retiredState(source.TurnID)
		s.mu.Unlock()
		// Idle turns can still deliver content long after they leave the checkpoint window.
		// A completed turn, however, may have first appeared at completion.
		pastTurn := retired && (!entry.completed || active != "" || source.TurnID == checkpoint.previous)
		if lateCompletion || pastTurn && active != source.TurnID {
			return nil
		}
		switch firstBusiness {
		case "", agent.EventSessionError:
			return nil
		case agent.EventAgentToolCallChunk, agent.EventAgentToolResult:
			key := toolIdentityKey{threadID: source.ThreadID, turnID: source.TurnID, itemID: source.ItemID}
			_, carried := s.carriedCommands[key]
			if carried || !s.acceptsMainTurnContent(source.TurnID) {
				return nil
			}
		}
		checkpoint.advance(source.TurnID, s.overlap.delivered)
		seen = checkpoint.facts
	}
	maps.Copy(seen, changes)
	return nil
}

func (s *session) publishObservedBatch(source ct.EventIdentity, events []agent.Event) error {
	accepted, err := s.stream.TryPublishInteractionBatch(events, &s.mu, s.interactions.Publish)
	if err == nil && accepted {
		s.recordObservedCommand(source, events)
	}
	return err
}

func (s *session) recordObservedCommand(source ct.EventIdentity, events []agent.Event) {
	if source.ThreadID != s.id || source.TurnID == "" || source.ItemID == "" {
		return
	}
	key := toolIdentityKey{threadID: source.ThreadID, turnID: source.TurnID, itemID: source.ItemID}
	for _, event := range events {
		switch payload := event.Payload.(type) {
		case agent.ToolCallPayload:
			if payload.Kind == agent.ToolKindExecute && payload.ToolCallID == key.itemID && payload.Status == "in_progress" && !s.pendingCommand(key) {
				s.rememberToolIdentity(key, toolIdentity{kind: payload.Kind, toolName: payload.ToolName, provider: payload.Provider})
			}
		case agent.ToolResultPayload:
			if payload.Kind != agent.ToolKindExecute || payload.ToolCallID != key.itemID || !s.pendingCommand(key) {
				continue
			}
			switch payload.Status {
			case "completed", "failed", "declined":
				s.forgetToolIdentity(key)
				if _, carried := s.carriedCommands[key]; carried {
					s.carriedCommands[key] = true
				}
			}
		}
	}
}

type retainedTurn struct {
	ct.Turn
	method       string
	commandsOnly bool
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
	pendingTurns := make(map[string]bool)
	for key := range s.toolIdentities {
		if s.pendingCommand(key) {
			pendingTurns[key.turnID] = true
		}
	}
	var turns, pending []retainedTurn
	foundBoundary := false
	for {
		for _, turn := range page.Data {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if turn.ID == "" || seen[turn.ID] || turn.ItemsView.ValueOr(ct.TurnItemsViewFull) != ct.TurnItemsViewFull {
				return nil, errors.New("invalid Codex recovery turn or incomplete item view")
			}
			seen[turn.ID] = true
			if pendingTurns[turn.ID] {
				pending = append(pending, retainedTurn{Turn: turn, method: method, commandsOnly: true})
				delete(pendingTurns, turn.ID)
			}
			if !foundBoundary && turn.ID != s.checkpoint.previous {
				turns = append(turns, retainedTurn{Turn: turn, method: method})
			}
			foundBoundary = foundBoundary || turn.ID == s.checkpoint.current || turn.ID == s.checkpoint.previous
			if foundBoundary && len(pendingTurns) == 0 {
				break
			}
		}
		if foundBoundary && len(pendingTurns) == 0 || !paged || page.NextCursor.IsNull() {
			if !foundBoundary {
				turns = nil
			}
			for _, turn := range turns {
				delete(seen, turn.ID)
			}
			pending = slices.DeleteFunc(pending, func(turn retainedTurn) bool { return !seen[turn.ID] })
			turns = append(turns, pending...)
			slices.Reverse(turns)
			return turns, nil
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
		if !turn.commandsOnly {
			s.overlap.candidate.advance(turn.ID, s.overlap.delivered)
			s.overlap.turns[turn.ID] = true
		}
		for _, item := range turn.Items {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := client.Err(); err != nil {
				return err
			}
			_, id := threadItemIdentity(item)
			source := ct.EventIdentity{ThreadID: s.id, TurnID: turn.ID, ItemID: id}
			projection := projector
			key := toolIdentityKey{threadID: source.ThreadID, turnID: source.TurnID, itemID: source.ItemID}
			observedCommand := item.CommandExecution != nil && s.pendingCommand(key)
			if turn.commandsOnly && (!observedCommand || !commandFinished(item.CommandExecution.Status)) {
				continue
			}
			if observedCommand {
				projection = s
			}
			events, err := projection.retainedItem(source, item, turn)
			if err != nil {
				return err
			}
			if turn.commandsOnly {
				// These results belong to turns older than the recovery window.
				err = s.publishObservedBatch(source, events)
			} else {
				err = s.publishObserved(codex.Received{Source: source}, events, false)
			}
			if err != nil {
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
		if !turn.commandsOnly && item.FunctionCallOutput == nil {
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
