package agentcodex

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/corelease"
	"github.com/zoumo/agent-sdk-go/agent/internal/telemetry"
	"github.com/zoumo/agent-sdk-go/client/codex"
	ct "github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/internal/codexbridge"
	"github.com/zoumo/agent-sdk-go/mcp"
)

var _ agent.CoverageCore = (*Core)(nil)

type recoverableSession struct{ *session }

func (s *recoverableSession) Coverage() agent.HistoryCoverageReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.coverage == nil {
		return agent.HistoryCoverageReport{Status: agent.HistoryCoverageUnknown}
	}
	return s.coverage.Clone()
}

// ResumeWithCoverage reattaches to an existing Codex root thread, buffers live
// notifications before the resume response returns, reads full descending pages
// back to the requested anchor (or the full history when provably complete),
// merges overlapping facts, and reports explicit coverage or gaps.
// Ordinary Core.Resume remains ExcludeTurns=true and never claims completeness.
func (p *Core) ResumeWithCoverage(ctx context.Context, options agent.RecoveryOptions) (_ agent.RecoverableSession, err error) {
	ctx, observation := p.telemetry.Begin(ctx, telemetry.Resume)
	defer func() {
		err = corelease.OpenError(err)
		observation.End("", err)
	}()
	if options.PermissionPreset == "" {
		options.PermissionPreset = agent.DefaultPermissionPreset
	}
	if err := options.Validate(); err != nil {
		return nil, err
	}
	if err := p.validateOpenOptions(options.OpenOptions); err != nil {
		return nil, err
	}
	permissions, err := (Permissions{}).resolve(options.PermissionPreset)
	if err != nil {
		return nil, err
	}
	tools, config, err := p.openingConfiguration(options.OpenOptions)
	if err != nil {
		return nil, err
	}
	dynamicTools := bindDynamicTools(options.DynamicTools)
	request := codex.SessionOptions{
		Resume: &ct.ThreadResumeParams{
			ApprovalPolicy:        permissions.ApprovalPolicy,
			ApprovalsReviewer:     permissions.ApprovalsReviewer,
			Config:                config,
			Cwd:                   ct.Some(options.Cwd),
			DeveloperInstructions: developerInstructions(options.AdditionalSystemPrompt),
			ExcludeTurns:          ct.Some(true),
			InitialTurnsPage: ct.Some(ct.ThreadResumeInitialTurnsPageParams{
				ItemsView:     ct.Some(ct.TurnItemsViewFull),
				SortDirection: ct.Some(ct.SortDirectionDesc),
			}),
			Model:       optionalString(options.Config.Model),
			Permissions: permissions.ProfileID,
			Sandbox:     permissions.Sandbox,
			ThreadID:    options.SessionID,
		},
		MCPServers: mcp.CloneServers(options.MCPServers),
		MCPFiles:   options.MCPFiles,
	}

	var (
		process    *localProcess
		handoffErr error
		released   = true
		reservedID string
	)
	reserveID := func(id string) error {
		if _, taken := p.threadIDs.LoadOrStore(id, struct{}{}); taken {
			return nativeOperationError("resume", &codex.CallError{
				Method: "thread/resume", Dispatch: codex.NotSent, Cause: codex.ErrOwnershipConflict,
			})
		}
		reservedID = id
		return nil
	}

	created, err := p.leases.Open(ctx, func(ctx context.Context, client *codex.Client) (_ *session, err error) {
		if owner := p.process.Load(); owner != nil {
			if !owner.beginAttachment(client.Done()) {
				cause := client.Err()
				if cause == nil {
					cause = codex.ErrClosed
				}
				return nil, nativeOperationError("resume", cause)
			}
			process = owner
		}
		if p.threadIDs != nil {
			if err := reserveID(request.Resume.ThreadID); err != nil {
				return nil, err
			}
		}
		if ctx == nil {
			return nil, nativeOperationError("resume", codex.ErrInvalidInput)
		}
		if err := ctx.Err(); err != nil {
			return nil, nativeOperationError("resume", err)
		}
		request.Client = client
		request.ShellEnv = maps.Clone(options.ShellEnv)
		resolved, err := request.ResolveConfig()
		if err != nil {
			return nil, nativeOperationError("resume", err)
		}

		var h replayAttachment
		if _, err := beforeResume(ctx, client, request.Resume.ThreadID, options.Cwd, &h, options.RequireUnarchived); err != nil {
			return nil, err
		}
		resolved = resolveThreadFeatures(ctx, options.Cwd, options.Tools.DisableSubagents, resolved)
		released = false

		// Buffer live events from the moment thread/resume begins.
		openCtx := context.WithValue(ctx, codexbridge.RecoveryKey{}, true)
		native, err := codex.Open(openCtx, resolved)
		if err != nil {
			_, released = errors.AsType[*codex.ResumeReleasedError](err)
			if call, ok := errors.AsType[*codex.CallError](err); ok && call.Method == "thread/resume" {
				released = released || call.Dispatch == codex.NotSent
			}
			if errors.Is(err, codex.ErrAttachmentOutputLost) {
				handoffErr = codex.ErrAttachmentOutputLost
			}
			return nil, nativeOperationError("resume", err)
		}
		defer func() { //nolint:contextcheck // Native cleanup must outlive the operation context.
			if err != nil {
				discarded, confirmed, cleanupErr := native.AbortWithRelease()
				released = confirmed
				if discarded > 0 {
					handoffErr = codex.ErrAttachmentOutputLost
				}
				err = attachmentError(preparingReplay, err, cleanupErr)
			}
		}()

		resp, ok := native.ResumeResponse()
		if !ok || resp.Cwd != h.source.Thread.Cwd {
			return nil, errors.New("missing or conflicting Codex resume evidence")
		}
		if err := h.verifyThread(resp.Thread, h.source.Thread.ID, h.source.Thread.Cwd, false); err != nil {
			return nil, err
		}
		after, err := threadMetadata(ctx, client, h.source.Thread.ID, true)
		if err != nil {
			return nil, err
		}
		if !sameResumeThread(h.source.Thread, after) || !sameHistoryThread(resp.Thread, after) {
			return nil, errors.New("resume changed Codex history source")
		}
		h.source.Thread = after
		if options.PermissionPreset != "" && !permissions.confirmed(native, true) {
			return nil, adapterError(agent.ErrorNativeRejected, ErrorReasonPermissionPresetMismatch,
				"Codex did not confirm the requested approval and sandbox settings", nil)
		}

		created := newSession(p, native, tools, dynamicTools, process, options.DisableNativeEvents) //nolint:contextcheck // Session teardown runs on session lifetime, not open ctx.
		created.serverInfo = client.ServerInfo()
		if p.threadIDs != nil {
			created.client = client
			created.recovery = recoveryOptions(resolved, native)
		}
		evidence, err := json.Marshal(h.source)
		if err != nil {
			return nil, err
		}
		source := agent.HistorySource{SessionID: after.ID, Scope: agent.HistoryMainSession, Native: evidence}
		report := created.catchUpCoverage(ctx, client, h.source, source, resp, options.Anchor)
		created.mu.Lock()
		created.coverage = &report
		created.mu.Unlock()
		if report.Status != agent.HistoryCoverageComplete {
			gapEvent, gapErr := created.sessionErrorEvent(
				codex.Received{Source: ct.EventIdentity{ThreadID: created.ID()}},
				"history/coverage",
				"history_coverage_gap",
				"history coverage could not be verified: "+report.GapReason,
				map[string]any{
					"gapReason":  report.GapReason,
					"gapDetail":  report.GapDetail,
					"nativeHome": h.source.NativeHome,
				},
			)
			if gapErr == nil {
				if pushErr := created.pushEvents([]agent.Event{gapEvent}); pushErr != nil {
					return nil, pushErr
				}
			}
		}
		if text := options.AdditionalSystemPrompt; text != "" {
			if err := appendResumeInstructions(ctx, native, text); err != nil {
				return nil, nativeOperationError("resume", err)
			}
		}
		// Only the FIFO prefix queued during catch-up overlaps the full history.
		// With no pending frames the retained tail is already the live checkpoint.
		if created.overlap.delivered != nil {
			_, created.overlap.remaining = codexbridge.PendingEvents(native)
			if created.overlap.remaining == 0 {
				created.overlap = recoveryOverlap{}
			}
		}
		return created, nil
	})
	if err != nil {
		if reservedID != "" {
			p.threadIDs.Delete(reservedID)
		}
		if process != nil {
			process.finishAttachment(handoffErr)
		}
		return nil, &agent.OpenFailure{Cause: err, Released: released}
	}
	created.start() //nolint:contextcheck // Observation loop runs for the session lifetime, not the open call.
	return &recoverableSession{created}, nil
}

func (s *session) catchUpCoverage(
	ctx context.Context,
	client *codex.Client,
	hs HistorySource,
	source agent.HistorySource,
	resp ct.ThreadResumeResponse,
	anchor *agent.HistoryCoverageAnchor,
) agent.HistoryCoverageReport {
	report := agent.HistoryCoverageReport{
		Status: agent.HistoryCoverageGap,
		Source: source,
	}
	if anchor != nil {
		copied := *anchor
		report.Anchor = &copied
		if copied.SessionID != "" && copied.SessionID != hs.Thread.ID {
			report.GapReason = "anchor_session_mismatch"
			report.GapDetail = "saved anchor belongs to a different native session"
			return report
		}
		if copied.SourceDomain != "" && copied.SourceDomain != hs.NativeHome {
			report.GapReason = "anchor_domain_mismatch"
			report.GapDetail = "saved anchor belongs to a different native home"
			return report
		}
	}
	if hs.Thread.Ephemeral {
		report.GapReason = "ephemeral_thread"
		report.GapDetail = "ephemeral thread has no durable retained history"
		return report
	}
	mode := string(hs.Thread.HistoryMode.ValueOr(""))
	if anchor != nil && anchor.HistoryMode != "" && anchor.HistoryMode != mode {
		if mode == "" {
			report.GapReason = "history_mode_unverified"
			report.GapDetail = "thread omitted the history mode recorded in the anchor"
			return report
		}
		report.GapReason = "history_mode_changed"
		report.GapDetail = "history mode changed from " + anchor.HistoryMode + " to " + mode + "; IDs may be renumbered"
		return report
	}

	page, paged := resp.InitialTurnsPage.Get()
	if !paged {
		if mode == string(ct.ThreadHistoryModeLegacy) {
			return s.catchUpLegacyCoverage(ctx, client, hs, report, anchor)
		}
		report.GapReason = "missing_initial_turns_page"
		report.GapDetail = "resume response did not include initialTurnsPage"
		return report
	}

	turns, foundAnchor, gapReason, gapDetail := collectCoverageTurns(ctx, client, hs.Thread.ID, page, anchor)
	if gapReason != "" {
		report.GapReason = gapReason
		report.GapDetail = gapDetail
		return report
	}
	if anchor != nil && !foundAnchor {
		report.GapReason = "anchor_lost"
		report.GapDetail = "requested anchor turn was not found before history exhaustion"
		return report
	}
	final, err := threadMetadata(ctx, client, hs.Thread.ID, true)
	if err != nil {
		report.GapReason = "metadata_check_failed"
		report.GapDetail = err.Error()
		return report
	}
	if !sameHistoryThread(hs.Thread, final) {
		report.GapReason = "metadata_drifted"
		report.GapDetail = "thread metadata changed during coverage read"
		return report
	}

	// Emit retained turns in ascending order and deduplicate against buffered live events.
	slices.Reverse(turns)
	return s.finishCoverage(hs, report, turns)
}

func (s *session) finishCoverage(hs HistorySource, report agent.HistoryCoverageReport, turns []retainedTurn) agent.HistoryCoverageReport {
	// As in resumedTurn, an idle snapshot cannot confirm a running turn.
	if hs.Thread.Status.Idle != nil && slices.ContainsFunc(turns, func(t retainedTurn) bool {
		return t.Status == ct.TurnStatusInProgress
	}) {
		report.GapReason = "turn_status_conflict"
		report.GapDetail = "idle thread contains an in-progress turn"
		return report
	}
	mode := string(hs.Thread.HistoryMode.ValueOr(""))
	nextAnchor, err := s.projectCoverageTurns(turns, hs.NativeHome, mode)
	if err != nil {
		report.GapReason = "projection_failed"
		report.GapDetail = err.Error()
		return report
	}
	report.Rebuilt = report.Anchor == nil
	report.Status = agent.HistoryCoverageComplete
	if nextAnchor != nil {
		nextAnchor.SourceDomain = hs.NativeHome
		nextAnchor.SessionID = hs.Thread.ID
		nextAnchor.HistoryMode = mode
		report.NextAnchor = nextAnchor
	} else if report.Anchor != nil {
		copied := *report.Anchor
		report.NextAnchor = &copied
	}
	return report
}

func (s *session) catchUpLegacyCoverage(
	ctx context.Context,
	client *codex.Client,
	hs HistorySource,
	report agent.HistoryCoverageReport,
	anchor *agent.HistoryCoverageAnchor,
) agent.HistoryCoverageReport {
	first, err := client.ReadThread(ctx, ct.ThreadReadParams{ThreadID: hs.Thread.ID, IncludeTurns: ct.Some(true)})
	if err != nil {
		report.GapReason = "page_read_failed"
		report.GapDetail = err.Error()
		return report
	}
	second, err := client.ReadThread(ctx, ct.ThreadReadParams{ThreadID: hs.Thread.ID, IncludeTurns: ct.Some(true)})
	if err != nil {
		report.GapReason = "page_read_failed"
		report.GapDetail = err.Error()
		return report
	}
	if !sameHistoryThread(first.Thread, hs.Thread) || !sameHistoryThread(second.Thread, hs.Thread) {
		report.GapReason = "metadata_drifted"
		report.GapDetail = "legacy thread metadata changed during read"
		return report
	}
	b1, err1 := json.Marshal(first.Thread.Turns)
	b2, err2 := json.Marshal(second.Thread.Turns)
	if err1 != nil || err2 != nil || sha256.Sum256(b1) != sha256.Sum256(b2) {
		report.GapReason = "metadata_drifted"
		report.GapDetail = "legacy turns changed between verification reads"
		return report
	}
	turns := make([]retainedTurn, 0, len(first.Thread.Turns))
	for _, t := range first.Thread.Turns {
		if t.ID == "" || t.ItemsView.ValueOr(ct.TurnItemsViewFull) != ct.TurnItemsViewFull {
			report.GapReason = "incomplete_item_view"
			report.GapDetail = "legacy turn is missing ID or full item view"
			return report
		}
		turns = append(turns, retainedTurn{Turn: t, method: "thread/read"})
	}
	if anchor != nil {
		found := -1
		for i, t := range turns {
			if t.ID == anchor.TurnID {
				found = i
				break
			}
		}
		if found < 0 {
			report.GapReason = "anchor_lost"
			report.GapDetail = "legacy anchor turn was not found in full read"
			return report
		}
		if !hasCoverageItem(turns[found].Turn, anchor.ItemID) {
			report.GapReason = "anchor_item_lost"
			report.GapDetail = "saved item was not found in the anchor turn"
			return report
		}
		turns = turns[found:]
	}
	return s.finishCoverage(hs, report, turns)
}

// Turn-only anchors can cover an empty turn. An item anchor must still be
// present in that same turn, even when its content has been revised.
func hasCoverageItem(turn ct.Turn, itemID string) bool {
	return itemID == "" || slices.ContainsFunc(turn.Items, func(item ct.ThreadItem) bool {
		return parseThreadItem(item).id == itemID
	})
}

func collectCoverageTurns(
	ctx context.Context,
	client *codex.Client,
	threadID string,
	page ct.TurnsPage,
	anchor *agent.HistoryCoverageAnchor,
) (turns []retainedTurn, foundAnchor bool, gapReason, gapDetail string) {
	cursors := historyCursorSet{}
	seen := make(map[string]bool)
	method := "thread/resume"
	for {
		for _, turn := range page.Data {
			if err := ctx.Err(); err != nil {
				return nil, false, "canceled", err.Error()
			}
			if turn.ID == "" {
				return nil, false, "invalid_turn", "turn is missing id"
			}
			if seen[turn.ID] {
				return nil, false, "duplicate_turn_id", "turn appeared more than once: " + turn.ID
			}
			if turn.ItemsView.ValueOr("") != ct.TurnItemsViewFull {
				return nil, false, "incomplete_item_view", "turn itemsView is not full: " + turn.ID
			}
			seen[turn.ID] = true
			turns = append(turns, retainedTurn{Turn: turn, method: method})
			if anchor != nil && anchor.TurnID != "" && turn.ID == anchor.TurnID {
				if !hasCoverageItem(turn, anchor.ItemID) {
					return nil, false, "anchor_item_lost", "saved item was not found in the anchor turn"
				}
				return turns, true, "", ""
			}
		}
		if page.NextCursor.IsNull() {
			return turns, foundAnchor, "", ""
		}
		cursor, err := cursors.advance(page.NextCursor)
		if err != nil {
			if !page.NextCursor.IsSet() {
				return nil, false, "missing_exhaustion_evidence", err.Error()
			}
			return nil, false, "nonadvancing_cursor", err.Error()
		}
		next, err := client.ListThreadTurns(ctx, ct.ThreadTurnsListParams{
			ThreadID:      threadID,
			Cursor:        cursor,
			SortDirection: ct.Some(ct.SortDirectionDesc),
			ItemsView:     ct.Some(ct.TurnItemsViewFull),
		})
		if err != nil {
			return nil, false, "page_read_failed", err.Error()
		}
		page.NextCursor = next.NextCursor
		page.Data = make([]ct.Turn, len(next.Data))
		for index, entry := range next.Data {
			page.Data[index] = ct.Turn{
				ID: entry.ID, Status: entry.Status, Items: entry.Items, ItemsView: entry.ItemsView,
			}
		}
		method = "thread/turns/list"
	}
}

func (s *session) projectCoverageTurns(
	turns []retainedTurn,
	nativeHome string,
	historyMode string,
) (*agent.HistoryCoverageAnchor, error) {
	if len(turns) == 0 {
		return nil, nil
	}
	delivered := make(map[string]turnFacts)
	var (
		lastTurnID string
		lastItemID string
	)
	projector := &session{id: s.id}
	for _, turn := range turns {
		facts := delivered[turn.ID]
		if facts == nil {
			facts = make(turnFacts)
			delivered[turn.ID] = facts
		}
		lastTurnID = turn.ID
		lastItemID = ""
		for _, native := range turn.Items {
			item := parseThreadItem(native)
			source := ct.EventIdentity{ThreadID: s.id, TurnID: turn.ID, ItemID: item.id}
			events, err := projector.retainedItem(source, item, turn, native.CommandExecution)
			if err != nil {
				return nil, err
			}
			if item.id != "" {
				lastItemID = item.id
			}
			var filtered []agent.Event
			for _, event := range events {
				if event.Meta == nil {
					event.Meta = make(map[string]any)
				}
				if nativeHome != "" {
					event.Meta["nativeHome"] = nativeHome
				}
				if codexMeta, ok := event.Meta["codex"].(map[string]any); ok {
					if historyMode != "" {
						codexMeta["historyMode"] = historyMode
					}
					if item.nativeType != "" {
						codexMeta["nativeType"] = item.nativeType
					}
					if item.clientID != "" {
						codexMeta["clientId"] = item.clientID
					}
				}
				if fact := completeFact(event); fact.item != "" {
					version, err := versionOf(event)
					if err != nil {
						return nil, err
					}
					if prev, ok := facts[fact]; ok && prev.covers(version) {
						continue
					}
					facts[fact] = version
				}
				filtered = append(filtered, event)
			}
			if len(filtered) > 0 {
				if err := s.pushEvents(filtered); err != nil {
					return nil, err
				}
			}
		}
	}
	// Seed checkpoint facts so buffered live events overlapping the caught-up
	// tail are deduplicated while genuine revisions still flow through.
	if lastTurnID != "" {
		s.checkpoint.advance(lastTurnID, delivered)
		s.overlap.delivered = delivered
		s.overlap.candidate = s.checkpoint
		s.overlap.turns = make(map[string]bool, len(turns))
		for _, t := range turns {
			s.overlap.turns[t.ID] = true
		}
	}
	if lastTurnID == "" {
		return nil, nil
	}
	return &agent.HistoryCoverageAnchor{TurnID: lastTurnID, ItemID: lastItemID}, nil
}
