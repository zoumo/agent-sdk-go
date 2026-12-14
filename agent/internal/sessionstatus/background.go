// Package sessionstatus maintains live background observations and authority.
// An adapter holds its session lock when using Background.
package sessionstatus

import (
	"cmp"
	"crypto/rand"
	"encoding/json"
	"maps"
	"slices"

	"github.com/zoumo/agent-sdk-go/agent"
)

const capabilityField = "_sdkCapability"

// Background owns a complete reported list for one attachment. A revision
// check lets adapters ignore asynchronous observations superseded by newer
// notifications, terminal evidence, or a replacement attachment.
type Background struct {
	revision uint64
	entries  map[workKey]entry
}

type workKey struct {
	kind agent.BackgroundKind
	id   string
}

type entry struct {
	work   agent.BackgroundWork
	native *agent.BackgroundCancel
}

func (b *Background) Revision() uint64 { return b.revision }

// Invalidate drops live authority and supersedes all in-flight observations.
func (b *Background) Invalidate() {
	b.revision++
	b.entries = nil
}

// Snapshot returns a detached copy. The ordering is stable across observations
// of the same set.
func (b *Background) Snapshot(state agent.SessionState) agent.SessionStatus {
	if state == "" {
		state = agent.StateUnknown
	}
	status := agent.SessionStatus{State: state, Background: make([]agent.BackgroundWork, 0, len(b.entries))}
	for _, key := range slices.SortedFunc(maps.Keys(b.entries), compareKeys) {
		work := b.entries[key].work
		work.Cancel = work.Cancel.Clone()
		status.Background = append(status.Background, work)
	}
	return status
}

// Update commits a background-only observation and creates its full state
// notification. Call it on the serialized observation path used for native
// foreground events. A nil payload means there is no change to publish.
func (b *Background) Update(revision uint64, state agent.SessionState, work []agent.BackgroundWork) (*agent.StateUpdatePayload, error) {
	changed, err := b.Replace(revision, work)
	if err != nil || !changed {
		return nil, err
	}
	snapshot := b.Snapshot(state)
	return &agent.StateUpdatePayload{PreviousState: snapshot.State, SessionStatus: snapshot}, nil
}

// Replace commits a complete observation. Cancel on the input is the
// adapter's native control object. The output snapshot adds SDK authority.
// The revision advances even for identical observations, so a poll begun
// before this observation cannot later undo it.
func (b *Background) Replace(revision uint64, work []agent.BackgroundWork) (changed bool, err error) {
	if revision != b.revision {
		return false, nil
	}
	next := make(map[workKey]entry, len(work))
	for _, item := range work {
		if err := item.Validate(); err != nil {
			return false, err
		}
		key := workKey{kind: item.Type, id: item.TerminalID + item.ToolCallID + item.SessionID}
		if _, exists := next[key]; exists {
			return false, &agent.Error{Code: agent.ErrorInvalidArgument, Message: "duplicate background work reference"}
		}
		native := item.Cancel
		if previous, ok := b.entries[key]; ok && previous.native.Equal(native) {
			item.Cancel = previous.work.Cancel
		} else if native != nil {
			item.Cancel, err = issue(native)
			if err != nil {
				return false, err
			}
		}
		next[key] = entry{work: item, native: native.Clone()}
	}
	changed = !maps.EqualFunc(b.entries, next, func(a, b entry) bool {
		return a.work == b.work
	})
	b.entries = next
	b.revision++
	return changed, nil
}

func issue(native *agent.BackgroundCancel) (*agent.BackgroundCancel, error) {
	var object map[string]json.RawMessage
	if err := native.Decode(&object); err != nil {
		return nil, err
	}
	if _, exists := object[capabilityField]; exists {
		return nil, &agent.Error{Code: agent.ErrorInvalidArgument, Message: "native cancel object uses a reserved member"}
	}
	capability, err := json.Marshal(rand.Text())
	if err != nil {
		return nil, err
	}
	object[capabilityField] = capability
	encoded, err := json.Marshal(object)
	if err != nil {
		return nil, err
	}
	return agent.NewBackgroundCancel(encoded)
}

// Resolve returns the stored native parameters of a currently authorized
// instance. The adapter must select the attachment and admit the fixed native
// operation under the same lock, and reconcile its outcome by that instance.
func (b *Background) Resolve(cancel *agent.BackgroundCancel) (*agent.BackgroundCancel, error) {
	if cancel == nil {
		return nil, &agent.Error{Code: agent.ErrorInvalidArgument, Message: "background cancel object is required"}
	}
	for _, entry := range b.entries {
		if entry.work.Cancel.Equal(cancel) {
			return entry.native.Clone(), nil
		}
	}
	return nil, &agent.Error{Code: agent.ErrorFailedPrecondition, Message: "background cancel object does not authorize a current work instance"}
}

func UnsupportedCancel() error {
	return &agent.Error{Code: agent.ErrorUnsupported, Message: "background cancellation is unavailable for this attachment"}
}

func compareKeys(a, b workKey) int {
	if kind := cmp.Compare(a.kind, b.kind); kind != 0 {
		return kind
	}
	return cmp.Compare(a.id, b.id)
}
