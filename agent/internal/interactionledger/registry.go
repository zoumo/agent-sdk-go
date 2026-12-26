package interactionledger

import (
	"cmp"
	"errors"
	"slices"

	"github.com/zoumo/agent-sdk-go/agent"
)

type Entry struct {
	Slot
	ref       agent.InteractionRef
	nativeID  string
	sequence  uint64
	published bool
}

func (e *Entry) LedgerEntry() *Entry { return e }

func (e *Entry) Ref() agent.InteractionRef { return e.ref }

type record interface {
	LedgerEntry() *Entry
}

// Registry owns live interaction authority for one Session. Its operations
// require the Session lock, so lifecycle changes and stream admission use the
// same critical section. A removed entry's Slot can settle outside that lock.
type Registry[Record record] struct {
	prefix   string
	sequence uint64
	byRef    map[agent.InteractionRef]Record
	byNative map[string]Record
}

func NewRegistry[Record record](prefix string) Registry[Record] {
	return Registry[Record]{prefix: prefix}
}

func (r *Registry[Record]) Register(nativeID string, value Record) (agent.InteractionRef, error) {
	entry := value.LedgerEntry()
	if entry.ref != "" {
		return "", errors.New("interaction entry was already registered")
	}
	if _, exists := r.byNative[nativeID]; exists {
		return "", errors.New("interaction native ID is already registered")
	}
	ref, err := newReference(r.prefix)
	if err != nil {
		return "", err
	}
	r.sequence++
	entry.ref = ref
	entry.nativeID = nativeID
	entry.sequence = r.sequence
	if r.byRef == nil {
		r.byRef = make(map[agent.InteractionRef]Record)
		r.byNative = make(map[string]Record)
	}
	r.byRef[ref] = value
	if nativeID != "" {
		r.byNative[nativeID] = value
	}
	return ref, nil
}

func (r *Registry[Record]) ByNative(nativeID string) Record { return r.byNative[nativeID] }

func (r *Registry[Record]) Get(ref agent.InteractionRef) Record { return r.byRef[ref] }

func (r *Registry[Record]) Len() int { return len(r.byRef) }

func (r *Registry[Record]) Publish(ref agent.InteractionRef) {
	if value, ok := r.byRef[ref]; ok {
		value.LedgerEntry().published = true
	}
}

func (r *Registry[Record]) Published(ref agent.InteractionRef) Record {
	var missing Record
	if value, ok := r.byRef[ref]; ok && value.LedgerEntry().published {
		return value
	}
	return missing
}

func (r *Registry[Record]) Pending() []Record {
	return r.ordered(func(value Record) bool {
		entry := value.LedgerEntry()
		return entry.published && entry.MayReturnToPending()
	})
}

func (r *Registry[Record]) Remove(ref agent.InteractionRef) {
	if value, ok := r.byRef[ref]; ok {
		delete(r.byRef, ref)
		delete(r.byNative, value.LedgerEntry().nativeID)
	}
}

func (r *Registry[Record]) All() []Record {
	return r.ordered(nil)
}

func (r *Registry[Record]) ordered(match func(Record) bool) []Record {
	var values []Record
	for _, value := range r.byRef {
		if match == nil || match(value) {
			values = append(values, value)
		}
	}
	slices.SortFunc(values, func(left, right Record) int {
		return cmp.Compare(left.LedgerEntry().sequence, right.LedgerEntry().sequence)
	})
	return values
}

func (r *Registry[Record]) Take(match func(Record) bool) []Record {
	taken := r.ordered(match)
	for _, value := range taken {
		r.Remove(value.LedgerEntry().ref)
	}
	return taken
}
