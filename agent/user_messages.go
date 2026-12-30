package agent

import (
	"context"
	"encoding/json"
	"maps"
	"strings"
)

// UserInputOperation identifies the user input operation being inspected.
type UserInputOperation string

const (
	UserInputOperationSubmit UserInputOperation = "submit"
	UserInputOperationSteer  UserInputOperation = "steer"
)

// UserCapabilityStatus describes what the current attachment can prove for one
// capability dimension without issuing a write probe.
type UserCapabilityStatus string

const (
	UserCapabilitySupported   UserCapabilityStatus = "supported"
	UserCapabilityUnsupported UserCapabilityStatus = "unsupported"
	UserCapabilityNotReady    UserCapabilityStatus = "not_ready"
	UserCapabilityUnknown     UserCapabilityStatus = "unknown"
)

// UserCapabilityFact records one independent user-message capability dimension
// and the concrete evidence backing it.
type UserCapabilityFact struct {
	Status UserCapabilityStatus `json:"status"`
	Basis  string               `json:"basis"`
}

// UserCapabilities reports four independent dimensions for an attachment and
// operation. None of these dimensions implies another.
type UserCapabilities struct {
	Echo        UserCapabilityFact `json:"echo"`
	External    UserCapabilityFact `json:"external"`
	History     UserCapabilityFact `json:"history"`
	Correlation UserCapabilityFact `json:"correlation"`
}

// UserCapabilityReporter is an optional Session capability for inspecting
// native echo, external-writer visibility, history readability, and request
// correlation on the current attachment without sending writes.
type UserCapabilityReporter interface {
	UserCapabilities(op UserInputOperation) UserCapabilities
}

// UserInputPurpose declares the trusted caller's purpose for a submission.
// Unknown or empty values are never inferred as human input from role.
type UserInputPurpose string

const (
	UserInputPurposeUser     UserInputPurpose = "user"
	UserInputPurposeInternal UserInputPurpose = "internal"
	UserInputPurposeCommand  UserInputPurpose = "command"
	UserInputPurposeContext  UserInputPurpose = "context"
)

// UserSubmitRequest separates the caller's original ordered content blocks
// from an optional history prefix that must travel in the same ordinary input.
// AttemptID is an opaque UUID persisted by the caller before send.
type UserSubmitRequest struct {
	InputID   string           `json:"inputId"`
	AttemptID string           `json:"attemptId"`
	Purpose   UserInputPurpose `json:"purpose"`
	Original  []ContentBlock   `json:"original"`
	Prefix    string           `json:"prefix,omitempty"`
}

// Validate checks that the structured submission request is well-formed.
func (r UserSubmitRequest) Validate() error {
	if r.InputID == "" {
		return invalidArgument("missing_input_id", "user submit inputId is required")
	}
	if r.AttemptID == "" {
		return invalidArgument("missing_attempt_id", "user submit attemptId is required")
	}
	if !validUUID(r.AttemptID) {
		return invalidArgument("invalid_attempt_id", "user submit attemptId must be a UUID")
	}
	switch r.Purpose {
	case UserInputPurposeUser, UserInputPurposeInternal, UserInputPurposeCommand, UserInputPurposeContext:
	default:
		return invalidArgument("invalid_input_purpose", "user submit purpose must be user, internal, command, or context")
	}
	return (Input{Content: r.Original}).Validate()
}

// EncodeUserSubmitContent is the single encoder used both for pre-send sizing
// and for assembling the outbound ordinary user input. Original is never
// mutated. When Prefix is non-empty and Original begins with an unannotated
// text block, Prefix is prepended to that block so single-text prompts remain
// one wire block; otherwise Prefix is prepended as a separate text block.
func EncodeUserSubmitContent(original []ContentBlock, prefix string) ([]ContentBlock, error) {
	if err := (Input{Content: original}).Validate(); err != nil {
		return nil, err
	}
	cloned := cloneContentBlocks(original)
	if prefix == "" {
		return cloned, nil
	}
	if len(cloned) > 0 && cloned[0].Text != nil && cloned[0].Text.Annotations == nil {
		cloned[0].Text.Text = prefix + cloned[0].Text.Text
		return cloned, nil
	}
	out := make([]ContentBlock, 0, len(cloned)+1)
	out = append(out, ContentBlock{Text: &ContentBlockText{Text: prefix}})
	out = append(out, cloned...)
	return out, nil
}

// UserSubmitEvidence describes the strongest stage proven for a local
// input.submitted fact. It never asserts native persistence or consumption.
type UserSubmitEvidence string

const (
	UserSubmitEvidenceWritten  UserSubmitEvidence = "written"
	UserSubmitEvidenceAccepted UserSubmitEvidence = "accepted"
)

// InputSubmittedFact is returned once with a successful SubmitUserInput result
// only when the frozen capability confirms this path has no regular native
// echo. It is never emitted through EventStream.Next and never stores a merged
// history prefix.
type InputSubmittedFact struct {
	Type      string             `json:"type"`
	EventID   string             `json:"eventId"`
	Root      string             `json:"root"`
	Source    string             `json:"source"`
	InputID   string             `json:"inputId"`
	AttemptID string             `json:"attemptId"`
	Purpose   UserInputPurpose   `json:"purpose"`
	Evidence  UserSubmitEvidence `json:"evidence"`
}

// UserSubmitResult returns the ordinary InputReceipt together with the frozen
// capability snapshot, the exact encoded outbound content, and an optional
// local InputSubmittedFact when no regular echo is proven for this attempt.
type UserSubmitResult struct {
	Receipt      InputReceipt        `json:"receipt"`
	Submitted    *InputSubmittedFact `json:"submitted,omitempty"`
	Capabilities UserCapabilities    `json:"capabilities"`
	Encoded      []ContentBlock      `json:"encoded,omitempty"`
}

// UserInputSubmitter is an optional Session capability for structured ordinary
// submission with separated original content and optional prefix.
type UserInputSubmitter interface {
	SubmitUserInput(ctx context.Context, req UserSubmitRequest) (UserSubmitResult, error)
}

// DialogueUserSource identifies whether a canonical user entry originated from
// a native observation or from a local SDK submission fact.
type DialogueUserSource string

const (
	DialogueUserSourceNative DialogueUserSource = "native"
	DialogueUserSourceLocal  DialogueUserSource = "local"
)

// DialogueUserKind classifies a projected user-side observation. Only
// DialogueUserKindHuman counts as a mainline human utterance.
type DialogueUserKind string

const (
	DialogueUserKindHuman      DialogueUserKind = "human"
	DialogueUserKindUnverified DialogueUserKind = "unverified"
	DialogueUserKindCommand    DialogueUserKind = "command"
	DialogueUserKindSynthetic  DialogueUserKind = "synthetic"
	DialogueUserKindToolResult DialogueUserKind = "tool_result"
	DialogueUserKindSubagent   DialogueUserKind = "subagent"
	DialogueUserKindInterrupt  DialogueUserKind = "interrupt"
	DialogueUserKindInject     DialogueUserKind = "inject"
	DialogueUserKindSystem     DialogueUserKind = "system"
)

// DialogueUser is the single canonical view produced by ProjectUser from a
// native user.message event, a recovered/replayed history event, or a local
// input.submitted fact.
type DialogueUser struct {
	Key          string             `json:"key"`
	Source       DialogueUserSource `json:"source"`
	Root         string             `json:"root"`
	Kind         DialogueUserKind   `json:"kind"`
	Content      []ContentBlock     `json:"content"`
	Author       string             `json:"author,omitempty"`
	Link         string             `json:"link,omitempty"`
	InputID      string             `json:"inputId,omitempty"`
	Evidence     string             `json:"evidence,omitempty"`
	AliasOf      string             `json:"aliasOf,omitempty"`
	Revision     bool               `json:"revision,omitempty"`
	Conflict     bool               `json:"conflict,omitempty"`
	Ambiguous    bool               `json:"ambiguous,omitempty"`
	Origin       string             `json:"origin,omitempty"`
	TurnID       string             `json:"turnId,omitempty"`
	NativeItemID string             `json:"nativeItemId,omitempty"`
	HistoryMode  string             `json:"historyMode,omitempty"`
	NativeDomain string             `json:"nativeDomain,omitempty"`
}

// CountsAsMainlineHuman reports whether this projected entry is a verified
// mainline human utterance eligible for mainline human counting.
func (d DialogueUser) CountsAsMainlineHuman() bool {
	return d.Kind == DialogueUserKindHuman && !d.Conflict && !d.Ambiguous
}

// UserCorrelationEntry supplies previously persisted correlation state to
// ProjectUser without making the SDK own application storage.
type UserCorrelationEntry struct {
	Key             string             `json:"key"`
	Root            string             `json:"root"`
	Domain          string             `json:"domain,omitempty"`
	InputID         string             `json:"inputId,omitempty"`
	AttemptID       string             `json:"attemptId,omitempty"`
	Purpose         UserInputPurpose   `json:"purpose,omitempty"`
	Original        []ContentBlock     `json:"original,omitempty"`
	Prefix          string             `json:"prefix,omitempty"`
	Evidence        string             `json:"evidence,omitempty"`
	Source          DialogueUserSource `json:"source,omitempty"`
	LinkedNativeKey string             `json:"linkedNativeKey,omitempty"`
}

// UserCorrelationState provides read-only lookup over previously persisted
// canonical keys and local request attempts.
type UserCorrelationState interface {
	ByAttempt(root, attemptID string) (UserCorrelationEntry, bool)
	ByKey(key string) (UserCorrelationEntry, bool)
}

// UserCorrelationMap is an in-memory read-only implementation of
// UserCorrelationState for callers and tests. Lookups accept zero values while
// Record initializes and mutates the entry maps.
//
//nolint:recvcheck // Lookups accept zero-value maps by value; Record initializes and mutates them.
type UserCorrelationMap struct {
	Keys     map[string]UserCorrelationEntry
	Attempts map[string]UserCorrelationEntry
}

// ByKey looks up an existing canonical entry by key.
func (m UserCorrelationMap) ByKey(key string) (UserCorrelationEntry, bool) {
	if m.Keys == nil {
		return UserCorrelationEntry{}, false
	}
	entry, ok := m.Keys[key]
	return entry, ok
}

// ByAttempt looks up a trusted local attempt by root session and attemptID.
func (m UserCorrelationMap) ByAttempt(root, attemptID string) (UserCorrelationEntry, bool) {
	if m.Attempts == nil || root == "" || attemptID == "" {
		return UserCorrelationEntry{}, false
	}
	entry, ok := m.Attempts[attemptMapKey(root, attemptID)]
	return entry, ok
}

// Record stores an entry into the map for key lookup and, when AttemptID is
// present, attempt lookup. Callers must only record verified 1:1 facts.
func (m *UserCorrelationMap) Record(entry UserCorrelationEntry) {
	if m.Keys == nil {
		m.Keys = make(map[string]UserCorrelationEntry)
	}
	if entry.Key != "" {
		m.Keys[entry.Key] = entry
	}
	// A later revision may omit the attempt token. Only the caller can
	// confirm which native key belongs to a particular submission.
	if entry.Source == DialogueUserSourceLocal && entry.LinkedNativeKey != "" && entry.AttemptID != "" {
		m.Keys[entry.LinkedNativeKey] = entry
	}
	if entry.Root != "" && entry.AttemptID != "" {
		if m.Attempts == nil {
			m.Attempts = make(map[string]UserCorrelationEntry)
		}
		m.Attempts[attemptMapKey(entry.Root, entry.AttemptID)] = entry
	}
}

func attemptMapKey(root, attemptID string) string {
	return root + "\x00" + attemptID
}

// UserObservation is one input to ProjectUser: either a native Event (live,
// recovery, or replay) or a local InputSubmittedFact with its original content.
type UserObservation struct {
	Event                *Event              `json:"event,omitempty"`
	Submitted            *InputSubmittedFact `json:"submitted,omitempty"`
	Original             []ContentBlock      `json:"original,omitempty"`
	NativeDomain         string              `json:"nativeDomain,omitempty"`
	AuthoritativeHistory bool                `json:"authoritativeHistory,omitempty"`
}

// ProjectUser maps one native user.message event or local input.submitted fact
// into the canonical DialogueUser projection. Non-user events return (nil, nil).
// It never guesses correlation by text, prefix, digest, turn, or arrival order.
// Project retained Claude blocks directly from Next before serializing the row.
// A serialized block alone cannot supply the rest of a multi-block record.
func ProjectUser(obs UserObservation, known UserCorrelationState) (*DialogueUser, error) {
	if obs.Event != nil && obs.Submitted != nil {
		return nil, invalidArgument("ambiguous_user_observation", "user observation must supply either Event or Submitted, not both")
	}
	if obs.Submitted != nil {
		return projectSubmittedUser(*obs.Submitted, obs.Original, obs.NativeDomain, known)
	}
	if obs.Event == nil {
		return nil, nil
	}
	if obs.Event.Type() != EventUserMessage {
		return nil, nil
	}
	return projectNativeUser(*obs.Event, obs.NativeDomain, obs.AuthoritativeHistory, known)
}

func projectSubmittedUser(fact InputSubmittedFact, original []ContentBlock, domain string, known UserCorrelationState) (*DialogueUser, error) {
	if fact.Type != "input.submitted" {
		return nil, invalidArgument("invalid_submitted_type", "submitted fact type must be input.submitted")
	}
	if fact.Source != string(DialogueUserSourceLocal) {
		return nil, invalidArgument("invalid_submitted_source", "submitted fact source must be local")
	}
	if !validUUID(fact.EventID) {
		return nil, invalidArgument("invalid_event_id", "submitted fact eventId must be a UUID")
	}
	if fact.Root == "" || fact.InputID == "" || fact.AttemptID == "" {
		return nil, invalidArgument("missing_submitted_identity", "submitted fact requires root, inputId, and attemptId")
	}
	if !validUUID(fact.AttemptID) {
		return nil, invalidArgument("invalid_attempt_id", "submitted fact attemptId must be a UUID")
	}
	if fact.Purpose != UserInputPurposeUser {
		return nil, invalidArgument("invalid_submitted_purpose", "submitted fact purpose must be user")
	}
	if fact.Evidence != UserSubmitEvidenceWritten && fact.Evidence != UserSubmitEvidenceAccepted {
		return nil, invalidArgument("invalid_submitted_evidence", "submitted fact evidence must be written or accepted")
	}
	if err := (Input{Content: original}).Validate(); err != nil {
		return nil, err
	}
	key := formatLocalUserKey(domain, fact.Root, fact.InputID)
	projected := &DialogueUser{
		Key:          key,
		Source:       DialogueUserSourceLocal,
		Root:         fact.Root,
		Kind:         DialogueUserKindHuman,
		Content:      cloneContentBlocks(original),
		Link:         fact.AttemptID,
		InputID:      fact.InputID,
		Evidence:     string(fact.Evidence),
		Origin:       "local",
		NativeDomain: domain,
	}
	if known == nil {
		return projected, nil
	}
	if existing, ok := known.ByKey(key); ok && existing.Source == DialogueUserSourceLocal {
		projected.Revision = true
	}
	if existing, ok := known.ByAttempt(fact.Root, fact.AttemptID); ok {
		if domainMismatch(domain, existing.Domain) || existing.Purpose != "" && existing.Purpose != fact.Purpose {
			projected.Conflict = true
			projected.Ambiguous = true
			projected.Kind = DialogueUserKindUnverified
			return projected, nil
		}
		if existing.Source == DialogueUserSourceNative && existing.Key != "" && existing.Key != key {
			if existing.LinkedNativeKey != "" && existing.LinkedNativeKey != existing.Key {
				projected.Conflict = true
				projected.Ambiguous = true
				projected.Kind = DialogueUserKindUnverified
				return projected, nil
			}
			projected.AliasOf = existing.Key
			projected.Revision = true
		} else if existing.Source == DialogueUserSourceLocal && existing.InputID != "" && existing.InputID != fact.InputID {
			projected.Conflict = true
			projected.Ambiguous = true
			projected.Kind = DialogueUserKindUnverified
		}
	}
	return projected, nil
}

func projectNativeUser(event Event, explicitDomain string, _ bool, known UserCorrelationState) (*DialogueUser, error) {
	payload, ok := event.Payload.(UserMessage)
	if !ok {
		return nil, nil
	}
	root := event.SessionID
	codexMeta := metaObject(event.Meta, "codex")
	claudeMeta := metaObject(event.Meta, "claude")

	domain := explicitDomain
	if domain == "" {
		if home := metaString(event.Meta, "nativeHome"); home != "" {
			domain = home
		} else if dir := metaString(claudeMeta, "configDir"); dir != "" {
			domain = dir
		}
	}

	sourceThreadID := metaString(codexMeta, "sourceThreadId")
	parentToolUseID := metaString(claudeMeta, "parentToolUseId")
	claudeSource := metaObject(claudeMeta, "source")
	claudeAgentID := metaString(claudeMeta, "agentId")
	claudeSourceSessionID := metaString(claudeSource, "sessionId")
	claudeSourceAgentID := metaString(claudeSource, "agentId")
	claudeSourceTaskID := metaString(claudeSource, "taskId")
	claudeSourceAssociationID := metaString(claudeSource, "associationId")
	claudeSourceRunID := metaString(claudeSource, "runId")
	claudeSourceToolUseID := metaString(claudeSource, "toolUseId")
	turnID := metaString(codexMeta, "turnId")
	nativeItemID := metaString(codexMeta, "itemId")
	if nativeItemID == "" {
		nativeItemID = metaString(claudeMeta, "uuid")
	}
	if nativeItemID == "" {
		nativeItemID = payload.MessageID
	}
	historyMode := metaString(codexMeta, "historyMode")

	origin := "live"
	if event.Replay != nil {
		origin = "replay"
	} else if method := metaString(codexMeta, "method"); method == "thread/resume" || method == "thread/turns/list" || method == "thread/read" {
		origin = "recovery"
	} else if metaString(claudeMeta, "origin") == "recovery" {
		origin = "recovery"
	}

	claudeChild := (claudeSourceSessionID != "" && claudeSourceSessionID != root) ||
		claudeAgentID != "" || claudeSourceAgentID != "" || claudeSourceTaskID != "" ||
		claudeSourceAssociationID != "" || claudeSourceRunID != "" || claudeSourceToolUseID != ""
	isSubagent := (sourceThreadID != "" && sourceThreadID != root) || parentToolUseID != "" || claudeChild
	claudeChildID := claudeAgentID
	for _, candidate := range []string{claudeSourceAgentID, claudeSourceTaskID, claudeSourceAssociationID, claudeSourceToolUseID, claudeSourceRunID} {
		if claudeChildID == "" {
			claudeChildID = candidate
		}
	}
	if claudeChildID == "" && claudeSourceSessionID != "" && claudeSourceSessionID != root {
		claudeChildID = claudeSourceSessionID
	}
	var link string
	if c := metaString(codexMeta, "clientId"); c != "" {
		link = c
	} else if c := metaString(claudeMeta, "clientId"); c != "" {
		link = c
	} else if c := metaString(claudeMeta, "userMessageUuid"); c != "" {
		link = c
	}

	var content []ContentBlock
	if value, present := claudeMeta["userRecord"]; present && origin != "live" {
		// A block is not a whole-row revision. The adapter retains the other
		// texts in memory only, keeping them out of serialized event metadata.
		record, ok := value.(interface{ UserContent() []ContentBlock })
		if !ok {
			return nil, invalidArgument("missing_user_record", "project the retained user event before serialization")
		}
		content = record.UserContent()
	} else {
		content = cloneContentBlocks(payload.Content)
	}
	key := formatNativeUserKey(domain, root, isSubagent, sourceThreadID, parentToolUseID, claudeChildID, turnID, nativeItemID, event.ItemID, historyMode, origin)
	projected := &DialogueUser{
		Key:          key,
		Source:       DialogueUserSourceNative,
		Root:         root,
		Kind:         DialogueUserKindUnverified,
		Content:      content,
		Link:         link,
		Origin:       origin,
		TurnID:       turnID,
		NativeItemID: nativeItemID,
		HistoryMode:  historyMode,
		NativeDomain: domain,
	}

	// Non-human, non-mainline classifications always win before local correlation.
	switch {
	case isSubagent:
		projected.Kind = DialogueUserKindSubagent
		return maybeMarkRevision(projected, known), nil
	case metaBool(claudeMeta, "isToolResult") || metaString(event.Meta, "purpose") == string(DialogueUserKindToolResult):
		projected.Kind = DialogueUserKindToolResult
		return maybeMarkRevision(projected, known), nil
	case metaBool(claudeMeta, "isCommandReplay") || isCommandOriginKind(metaString(claudeMeta, "originKind")):
		projected.Kind = DialogueUserKindCommand
		return maybeMarkRevision(projected, known), nil
	case metaBool(claudeMeta, "isInterrupt"):
		projected.Kind = DialogueUserKindInterrupt
		return maybeMarkRevision(projected, known), nil
	case metaBool(claudeMeta, "isSynthetic"):
		projected.Kind = DialogueUserKindSynthetic
		return maybeMarkRevision(projected, known), nil
	case metaString(event.Meta, "purpose") == string(UserInputPurposeContext) || metaString(event.Meta, "purpose") == string(DialogueUserKindInject):
		projected.Kind = DialogueUserKindInject
		return maybeMarkRevision(projected, known), nil
	case metaString(event.Meta, "purpose") == string(DialogueUserKindSystem):
		projected.Kind = DialogueUserKindSystem
		return maybeMarkRevision(projected, known), nil
	}

	if known != nil && applyUserCorrelation(projected, known) {
		return projected, nil
	}
	projected.Author = "unknown"
	if metaString(claudeMeta, "originKind") == "human" {
		projected.Kind = DialogueUserKindHuman
		projected.Evidence = "native"
	}
	return projected, nil
}

// The host can verify an independent native purpose or a one-to-one local
// attempt. A bare client ID, including one on a root userMessage, proves neither.
func applyUserCorrelation(row *DialogueUser, known UserCorrelationState) bool {
	prior, seen := known.ByKey(row.Key)
	row.Revision = seen
	entry := prior
	if row.Link != "" {
		if attempt, ok := known.ByAttempt(row.Root, row.Link); ok {
			entry = attempt
		}
	}
	kind := purposeToDialogueKind(entry.Purpose)
	if kind == DialogueUserKindUnverified || entry.Source != DialogueUserSourceLocal && entry.Source != DialogueUserSourceNative {
		return false
	}
	if entry.Root != row.Root || domainMismatch(row.NativeDomain, entry.Domain) ||
		entry.LinkedNativeKey != "" && entry.LinkedNativeKey != row.Key ||
		entry.Source == DialogueUserSourceNative && entry.Key != row.Key ||
		seen && prior.AttemptID != "" && row.Link != "" && prior.AttemptID != row.Link ||
		seen && prior.Purpose != "" && prior.Purpose != entry.Purpose {
		row.Conflict = true
		row.Ambiguous = true
		return true
	}
	if entry.Source == DialogueUserSourceLocal {
		if entry.AttemptID == "" || entry.AttemptID != row.Link && entry.LinkedNativeKey != row.Key {
			return false
		}
		if entry.Key != "" && entry.Key != row.Key {
			row.AliasOf = entry.Key
			row.Revision = true
		}
	} else {
		row.Author = "unknown"
	}
	if row.Link == "" {
		row.Link = entry.AttemptID
	}
	row.InputID = entry.InputID
	row.Kind = kind
	if len(entry.Original) > 0 && entry.AttemptID != "" {
		// Only a verified local attempt can supply the unwrapped question.
		row.Content = cloneContentBlocks(entry.Original)
	}
	row.Evidence = "native"
	return true
}

func maybeMarkRevision(projected *DialogueUser, known UserCorrelationState) *DialogueUser {
	if known == nil {
		return projected
	}
	if _, ok := known.ByKey(projected.Key); ok {
		projected.Revision = true
	}
	return projected
}

// Escape each opaque segment, including the escape byte itself. Keep the
// domain slot even when empty so it cannot shift the scope or coordinates.
var userKeyEscape = strings.NewReplacer("%", "%25", ":", "%3A")

func userKey(parts ...string) string {
	for i, part := range parts {
		parts[i] = userKeyEscape.Replace(part)
	}
	return strings.Join(parts, ":")
}

func formatLocalUserKey(domain, root, inputID string) string {
	return userKey("local", domain, root, inputID)
}

func formatNativeUserKey(domain, root string, isSubagent bool, sourceThreadID, parentToolUseID, childSourceID, turnID, nativeItemID, fallbackItemID, historyMode, origin string) string {
	parts := []string{"native", domain, root}
	if isSubagent {
		switch {
		case sourceThreadID != "" && sourceThreadID != root:
			childSourceID = sourceThreadID
		case parentToolUseID != "":
			childSourceID = parentToolUseID
		}
		parts = append(parts, "child", childSourceID)
	} else {
		parts = append(parts, "main")
	}
	// A single ID (Claude UUID) and a turn/item pair have different arity.
	// Tagged coordinates always include both slots, even for a missing turn.
	legacy := historyMode == "legacy" && origin != "live"
	if legacy {
		parts = append(parts, "legacy")
	}
	if nativeItemID == "" {
		parts = append(parts, "fallback", turnID, fallbackItemID)
	} else if turnID != "" || legacy {
		parts = append(parts, turnID, nativeItemID)
	} else {
		parts = append(parts, nativeItemID)
	}
	return userKey(parts...)
}

func purposeToDialogueKind(purpose UserInputPurpose) DialogueUserKind {
	switch purpose {
	case UserInputPurposeUser:
		return DialogueUserKindHuman
	case UserInputPurposeInternal:
		return DialogueUserKindSynthetic
	case UserInputPurposeCommand:
		return DialogueUserKindCommand
	case UserInputPurposeContext:
		return DialogueUserKindInject
	default:
		return DialogueUserKindUnverified
	}
}

func isCommandOriginKind(kind string) bool {
	switch kind {
	case "local_command_run", "command":
		return true
	default:
		return false
	}
}

func domainMismatch(a, b string) bool {
	return a != "" && b != "" && a != b
}

func metaObject(meta map[string]any, key string) map[string]any {
	if meta == nil {
		return nil
	}
	object, _ := meta[key].(map[string]any)
	return object
}

func metaString(meta map[string]any, key string) string {
	if meta == nil {
		return ""
	}
	value, _ := meta[key].(string)
	return value
}

func metaBool(meta map[string]any, key string) bool {
	if meta == nil {
		return false
	}
	value, _ := meta[key].(bool)
	return value
}

func cloneContentBlocks(blocks []ContentBlock) []ContentBlock {
	if blocks == nil {
		return nil
	}
	encoded, err := json.Marshal(blocks)
	if err != nil {
		return append([]ContentBlock(nil), blocks...)
	}
	var cloned []ContentBlock
	if err := json.Unmarshal(encoded, &cloned); err != nil {
		return append([]ContentBlock(nil), blocks...)
	}
	return cloned
}

// IsClaudeInterruptPlaceholder reports whether text matches the native Claude
// interrupt marker emitted as a user text frame.
func IsClaudeInterruptPlaceholder(text string) bool {
	trimmed := strings.TrimSpace(text)
	return strings.HasPrefix(trimmed, "[Request interrupted by user") && strings.HasSuffix(trimmed, "]")
}

// HistoryCoverageStatus summarizes whether a recovery read proved continuous
// coverage over the requested native range.
type HistoryCoverageStatus string

const (
	HistoryCoverageComplete HistoryCoverageStatus = "complete"
	HistoryCoverageGap      HistoryCoverageStatus = "gap"
	HistoryCoverageUnknown  HistoryCoverageStatus = "unknown"
)

// HistoryCoverageAnchor records a durable, connection-independent boundary
// for a native session.
type HistoryCoverageAnchor struct {
	SourceDomain string `json:"sourceDomain,omitempty"`
	SessionID    string `json:"sessionId"`
	HistoryMode  string `json:"historyMode,omitempty"`
	TurnID       string `json:"turnId,omitempty"`
	ItemID       string `json:"itemId,omitempty"`
	Cursor       string `json:"cursor,omitempty"`
	RecordUUID   string `json:"recordUuid,omitempty"`
}

// HistoryCoverageReport describes what a recovery read verified and any
// explicit gap that prevents advancing the caller's saved boundary.
type HistoryCoverageReport struct {
	Status     HistoryCoverageStatus  `json:"status"`
	Source     HistorySource          `json:"source"`
	Anchor     *HistoryCoverageAnchor `json:"anchor,omitempty"`
	NextAnchor *HistoryCoverageAnchor `json:"nextAnchor,omitempty"`
	Rebuilt    bool                   `json:"rebuilt,omitempty"`
	GapReason  string                 `json:"gapReason,omitempty"`
	GapDetail  string                 `json:"gapDetail,omitempty"`
}

// Clone returns an independent copy of the coverage report.
func (r HistoryCoverageReport) Clone() HistoryCoverageReport {
	out := r
	out.Source.Native = append(json.RawMessage(nil), r.Source.Native...)
	if r.Anchor != nil {
		anchor := *r.Anchor
		out.Anchor = &anchor
	}
	if r.NextAnchor != nil {
		next := *r.NextAnchor
		out.NextAnchor = &next
	}
	return out
}

// RecoveryOptions selects an existing native session and an optional prior
// coverage anchor for read-only catch-up before continuing live observation.
type RecoveryOptions struct {
	ResumeOptions
	Anchor *HistoryCoverageAnchor `json:"anchor,omitempty"`
}

// RecoverableSession is returned by CoverageCore.ResumeWithCoverage.
// Ordinary Core.Resume does not implement this interface or claim completeness.
type RecoverableSession interface {
	Session
	Coverage() HistoryCoverageReport
}

// CoverageCore is an optional Core capability that attaches to an existing
// native session, buffers live events first, reads full retained pages up to
// a verified anchor (or full rebuild when provably complete), merges overlaps,
// and reports explicit coverage or gaps without re-importing as a new session.
type CoverageCore interface {
	ResumeWithCoverage(ctx context.Context, options RecoveryOptions) (RecoverableSession, error)
}

// CloneMeta returns a shallow clone of event metadata (nil-safe).
func CloneMeta(meta map[string]any) map[string]any {
	if meta == nil {
		return nil
	}
	return maps.Clone(meta)
}
