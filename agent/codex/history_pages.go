package agentcodex

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"hash"
	"maps"
	"reflect"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/historyreader"
	ct "github.com/zoumo/agent-sdk-go/client/codex/types"
)

func (h *replayAttachment) read(ctx context.Context, consume historyreader.Consume) (agent.ReplayCompletedPayload, error) {
	scan := newHistoryScan(h, consume)
	result := agent.ReplayCompletedPayload{Meta: map[string]any{"atomic": false}}
	mode := h.source.Thread.HistoryMode.ValueOr("")
	putCursor(result.Meta, "itemsBackwardsCursor", h.cursor)
	switch {
	case mode == ct.ThreadHistoryModeLegacy:
		result.Verification = "ordered_legacy_second_read"
		if err := scan.verifyTwice(ctx, (*historyScan).legacy); err != nil {
			return agent.ReplayCompletedPayload{}, err
		}
	case h.cursor.IsSet() && (!h.cursor.IsNull() || mode == ct.ThreadHistoryModePaginated):
		result.Verification = "resume_item_cursor"
		if boundary, present := h.cursor.Get(); present {
			if err := scan.toBoundary(ctx, boundary); err != nil {
				return agent.ReplayCompletedPayload{}, err
			}
		}
	default:
		result.Verification = "ordered_second_read"
		if err := scan.verifyTwice(ctx, (*historyScan).turnPages); err != nil {
			return agent.ReplayCompletedPayload{}, err
		}
	}
	final, err := threadMetadata(ctx, h.client, h.source.Thread.ID, true)
	if err != nil {
		return agent.ReplayCompletedPayload{}, err
	}
	if !sameHistoryThread(h.source.Thread, final) {
		return agent.ReplayCompletedPayload{}, errors.New("codex: metadata changed during history read")
	}
	if len(scan.control) != 0 {
		result.Meta["controlRecords"] = scan.control
	}
	return result, nil
}

type historyScan struct {
	*replayAttachment
	consume              historyreader.Consume
	digest               hash.Hash
	pages, records, size int
	control              []json.RawMessage
}

func newHistoryScan(h *replayAttachment, consume historyreader.Consume) *historyScan {
	return &historyScan{replayAttachment: h, consume: consume, digest: sha256.New()}
}

func (s *historyScan) verifyTwice(ctx context.Context, walk func(*historyScan, context.Context) error) error {
	if err := walk(s, ctx); err != nil {
		return err
	}
	check := newHistoryScan(s.replayAttachment, nil)
	if err := walk(check, ctx); err != nil {
		return err
	}
	if !bytes.Equal(s.digest.Sum(nil), check.digest.Sum(nil)) {
		return errors.New("ordered Codex history changed during verification")
	}
	return nil
}

func (s *historyScan) page(v any, records int) error {
	s.pages++
	s.records += records
	if s.pages > 4096 || s.records > 100000 {
		return errors.New("codex: history page or record bound exceeded")
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.size += len(b)
	if s.size > 64<<20 {
		return errors.New("codex: history byte bound exceeded")
	}
	_, err = s.digest.Write(b)
	return err
}

func putCursor(meta map[string]any, key string, v ct.Optional[string]) {
	if value, ok := v.Get(); ok {
		meta[key] = value
	} else if v.IsNull() {
		meta[key] = nil
	}
}

type historyCursorSet map[string]bool

func (seen historyCursorSet) advance(next ct.Optional[string]) (ct.Optional[string], error) {
	if !next.IsSet() {
		return next, errors.New("missing Codex history exhaustion evidence")
	}
	if cursor, present := next.Get(); present {
		if cursor == "" || seen[cursor] {
			return next, errors.New("nonadvancing Codex history cursor")
		}
		seen[cursor] = true
	}
	return next, nil
}

func (s *historyScan) items(ctx context.Context, turn, cursor ct.Optional[string], direction ct.SortDirection, limit uint32) (ct.ThreadItemsListResponse, error) {
	p := ct.ThreadItemsListParams{ThreadID: s.source.Thread.ID, TurnID: turn, Limit: ct.Some(limit), SortDirection: ct.Some(direction)}
	if value, ok := cursor.Get(); ok {
		p.Cursor = ct.Some(ct.ThreadItemsListCursor{Value: &value})
	}
	page, err := s.client.ListThreadItems(ctx, p)
	if err == nil {
		err = s.page(page, len(page.Data))
	}
	return page, err
}

// Resolve the opaque inclusive resume cursor in its native direction. Match
// its turn and item IDs before verifying the full entry. The last page can
// contain items beyond the attachment boundary.
func (s *historyScan) toBoundary(ctx context.Context, cursor string) error {
	if cursor == "" {
		return errors.New("empty Codex resume cursor")
	}
	last, err := s.items(ctx, ct.Optional[string]{}, ct.Some(cursor), ct.SortDirectionDesc, 1)
	if err != nil {
		return err
	}
	if len(last.Data) != 1 || last.Data[0].TurnID == "" {
		return errors.New("codex: resume cursor did not identify one item")
	}
	return s.itemPages(ctx, ct.Optional[string]{}, map[string]any{"itemsBackwardsCursor": cursor, "direction": "asc"}, &last.Data[0])
}

func (s *historyScan) itemPages(ctx context.Context, turn ct.Optional[string], pagination map[string]any, boundary *ct.ThreadItemEntry) error {
	var boundaryID string
	if boundary != nil {
		_, boundaryID = threadItemIdentity(boundary.Item)
		if boundaryID == "" {
			return errors.New("codex: resume cursor item has no identity")
		}
	}
	var cursor ct.Optional[string]
	seen := historyCursorSet{}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, err := s.items(ctx, turn, cursor, ct.SortDirectionAsc, 100)
		if err != nil {
			return err
		}
		meta := maps.Clone(pagination)
		putCursor(meta, "itemCursor", cursor)
		putCursor(meta, "nextItemCursor", page.NextCursor)
		for _, entry := range page.Data {
			if entry.TurnID == "" || entry.TurnID != turn.ValueOr(entry.TurnID) {
				return errors.New("codex: history item parent mismatch")
			}
			reached := false
			if boundary != nil && entry.TurnID == boundary.TurnID {
				_, id := threadItemIdentity(entry.Item)
				reached = id == boundaryID
				if reached && !reflect.DeepEqual(entry, *boundary) {
					return errors.New("codex: resume boundary item changed during history read")
				}
			}
			meta["turnId"] = entry.TurnID
			if err := s.deliver(ctx, entry, meta); err != nil {
				return err
			}
			if reached {
				return nil
			}
		}
		cursor, err = seen.advance(page.NextCursor)
		if err != nil {
			return err
		}
		if cursor.IsNull() {
			if boundary != nil {
				return errors.New("codex: history exhausted before resume boundary")
			}
			return nil
		}
	}
}

func settledHistoryTurn(id string, status ct.TurnStatus) bool {
	return id != "" && (status == ct.TurnStatusCompleted || status == ct.TurnStatusFailed || status == ct.TurnStatusInterrupted)
}

func (s *historyScan) turnPages(ctx context.Context) error {
	var cursor ct.Optional[string]
	seen := historyCursorSet{}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, err := s.client.ListThreadTurns(ctx, ct.ThreadTurnsListParams{ThreadID: s.source.Thread.ID, SortDirection: ct.Some(ct.SortDirectionAsc), ItemsView: ct.Some(ct.TurnItemsViewFull), Limit: ct.Some(uint32(100)), Cursor: cursor})
		if err != nil {
			return err
		}
		if err := s.page(page, len(page.Data)); err != nil {
			return err
		}
		meta := map[string]any{"direction": "asc", "itemsView": "full"}
		putCursor(meta, "turnCursor", cursor)
		putCursor(meta, "nextTurnCursor", page.NextCursor)
		for _, t := range page.Data {
			if !settledHistoryTurn(t.ID, t.Status) || t.ItemsView.ValueOr("") != ct.TurnItemsViewFull {
				return errors.New("unsettled Codex turn or incomplete history view")
			}
			if err := s.itemPages(ctx, ct.Some(t.ID), meta, nil); err != nil {
				return err
			}
		}
		cursor, err = seen.advance(page.NextCursor)
		if err != nil || cursor.IsNull() {
			return err
		}
	}
}

func (s *historyScan) legacy(ctx context.Context) error {
	r, err := s.client.ReadThread(ctx, ct.ThreadReadParams{ThreadID: s.source.Thread.ID, IncludeTurns: ct.Some(true)})
	if err != nil {
		return err
	}
	if !sameHistoryThread(r.Thread, s.source.Thread) {
		return errors.New("legacy Codex history source changed")
	}
	count := len(r.Thread.Turns)
	for _, t := range r.Thread.Turns {
		count += len(t.Items)
	}
	if err := s.page(r, count); err != nil {
		return err
	}
	for _, t := range r.Thread.Turns {
		if !settledHistoryTurn(t.ID, t.Status) || t.ItemsView.ValueOr(ct.TurnItemsViewFull) != ct.TurnItemsViewFull {
			return errors.New("unsettled or incomplete legacy Codex turn")
		}
		for _, item := range t.Items {
			if err := s.deliver(ctx, ct.ThreadItemEntry{TurnID: t.ID, Item: item}, map[string]any{"turnId": t.ID, "itemsView": "full", "method": "thread/read"}); err != nil {
				return err
			}
		}
	}
	return nil
}
