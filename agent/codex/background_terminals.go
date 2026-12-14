package agentcodex

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
	ct "github.com/zoumo/agent-sdk-go/client/codex/types"
)

const terminalPollInterval = time.Second

// terminalFeed belongs to one receive loop. Observations and publication hold
// terminalOrder. Only its poller issues list RPCs, outside terminalOrder.
type terminalFeed struct {
	wake     chan struct{}
	sequence uint64
	disabled bool
	settled  map[string]bool
}

func (f *terminalFeed) refresh() {
	if f.disabled {
		return
	}
	f.sequence++
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

func (s *session) observeTerminalEdge(f *terminalFeed, received codex.Received) ([]agent.Event, error) {
	if f == nil || received.Event == nil || received.Source.ThreadID != s.id {
		return nil, nil
	}
	switch data := received.Event.Data.(type) {
	case *ct.TurnCompletedNotification:
		f.refresh()
	case *ct.ItemStartedNotification:
		if data.Item.CommandExecution != nil {
			f.refresh()
		}
	case *ct.ItemCompletedNotification:
		if !isCommandContinuation(received) {
			return nil, nil
		}
		itemID := received.Source.ItemID
		if !f.disabled {
			f.settled[itemID] = true
		}
		f.refresh()
		return s.removeSettledTerminals(f.settled)
	}
	return nil, nil
}

// Buffered completions seen during handoff are applied once recovery succeeds.
func (s *session) removeSettledTerminals(settled map[string]bool) ([]agent.Event, error) {
	if len(settled) == 0 || len(s.terminals) == 0 {
		return nil, nil
	}
	remaining := slices.DeleteFunc(slices.Clone(s.terminals), func(entry ct.ThreadBackgroundTerminal) bool {
		return settled[entry.ItemID]
	})
	if len(remaining) == len(s.terminals) {
		return nil, nil
	}
	return s.terminalEvents(remaining)
}

func (s *session) pollTerminals(ctx context.Context, native *codex.Session, feed *terminalFeed, awaitingSnapshot bool) error {
	// A resumed attachment can have live terminals without any known
	// command or prior listing to keep the poller awake.
	var next <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-feed.wake:
		case <-next:
		}
		s.terminalOrder.Lock()
		sequence := feed.sequence
		select {
		case <-feed.wake:
		default:
		}
		s.terminalOrder.Unlock()

		query, cancel := context.WithTimeout(ctx, 5*time.Second)
		found, err := native.ListBackgroundTerminals(query)
		cancel()
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		unsupported := errors.Is(err, codex.ErrUnsupportedBackgroundTerminals)
		if unsupported {
			s.terminalOrder.Lock()
			feed.disabled = true
			feed.settled = nil
			err := s.publishTerminals(nil)
			s.terminalOrder.Unlock()
			return err
		}
		s.terminalOrder.Lock()
		if err == nil && feed.sequence == sequence {
			// Ignore a native item already reported terminal. Retire its
			// tombstone once a complete listing also omits that item.
			current := make(map[string]bool, len(found))
			found = slices.DeleteFunc(found, func(terminal ct.ThreadBackgroundTerminal) bool {
				current[terminal.ItemID] = true
				return feed.settled[terminal.ItemID]
			})
			maps.DeleteFunc(feed.settled, func(itemID string, _ bool) bool { return !current[itemID] })
			awaitingSnapshot = false
			err = s.publishTerminals(found)
			if err != nil {
				s.terminalOrder.Unlock()
				return err
			}
		}
		pending := awaitingSnapshot || len(s.terminals) != 0
		if !pending {
			for key := range s.toolIdentities {
				if s.pendingCommand(key) {
					pending = true
					break
				}
			}
		}
		s.terminalOrder.Unlock()
		next = nil
		if pending {
			next = time.After(terminalPollInterval)
		}
	}
}

// publishTerminals runs on the same serialized publication path as foreground
// observations. It also retains the native item IDs for terminal notifications.
func (s *session) publishTerminals(terminals []ct.ThreadBackgroundTerminal) error {
	events, err := s.terminalEvents(terminals)
	if err != nil {
		return err
	}
	return s.pushEvents(events)
}

func (s *session) terminalEvents(terminals []ct.ThreadBackgroundTerminal) ([]agent.Event, error) {
	work := make([]agent.BackgroundWork, 0, len(terminals))
	for _, terminal := range terminals {
		work = append(work, agent.BackgroundWork{
			Type: agent.BackgroundTerminal, TerminalID: terminal.ProcessID, Title: terminal.Command,
		})
	}

	s.mu.Lock()
	if s.closed || s.recoveringLocked() {
		s.mu.Unlock()
		return nil, nil
	}
	payload, err := s.background.Update(s.background.Revision(), s.foregroundStateLocked(), work)
	if err == nil {
		s.terminals = terminals
	}
	s.mu.Unlock()
	if err != nil || payload == nil {
		return nil, err
	}
	event, err := s.newEvent(codex.Received{}, "thread/backgroundTerminals/list", "", *payload, time.Now().UTC(), nil)
	if err != nil {
		return nil, err
	}
	return []agent.Event{event}, nil
}
