package simulate

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/zoumo/agent-sdk-go/replay"
)

// Commitments survive admission edits, missing recordings and binding downgrades.
//
//go:embed commitments.json
var commitments []byte

const (
	behaviorCommitment = "behavior"
	replayCommitment   = "replay"
)

type commitment struct {
	ReplayProviders []string `json:"replayProviders"`
	replay.BehaviorRef
	Providers  []string `json:"providers"`
	Assertions []string `json:"assertions"`
}

func markCommitments(slots []coverageSlot) error {
	var policy []commitment
	if err := json.Unmarshal(commitments, &policy); err != nil {
		return err
	}
	if len(policy) == 0 {
		return fmt.Errorf("empty regression policy")
	}
	index := make(map[replay.BehaviorAdmissionItem]*coverageSlot, len(slots))
	for i := range slots {
		slot := &slots[i]
		index[replay.BehaviorAdmissionItem{Provider: slot.Provider, BehaviorRef: slot.BehaviorRef}] = slot
	}
	for _, item := range policy {
		if len(item.Providers)+len(item.ReplayProviders) == 0 || (len(item.Providers) > 0 && len(item.Assertions) == 0) {
			return fmt.Errorf("incomplete commitment for %s", item.BehaviorRef)
		}
		for i, provider := range slices.Concat(item.Providers, item.ReplayProviders) {
			slot := index[replay.BehaviorAdmissionItem{Provider: provider, BehaviorRef: item.BehaviorRef}]
			if slot == nil || slot.Commitment != "" {
				return fmt.Errorf("missing or duplicate commitment %s/%s", provider, item.BehaviorRef)
			}
			if i >= len(item.Providers) {
				slot.Commitment = replayCommitment
				continue
			}
			for _, id := range item.Assertions {
				if slot.Assertions[id] == "" {
					return fmt.Errorf("lost committed assertion %s/%s/%s", provider, item.BehaviorRef, id)
				}
			}
			slot.Commitment = behaviorCommitment
		}
	}
	return nil
}
