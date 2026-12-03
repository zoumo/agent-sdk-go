package simulate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	piproof "github.com/zoumo/agent-sdk-go/internal/testsupport/pi/behavior"
	"github.com/zoumo/agent-sdk-go/replay"
)

func init() {
	registerBehaviorObserver("pi", observePiBehavior)
}

func observePiBehavior(selected replay.BehaviorSelection, run runResult) ([]replay.BehaviorAssertion, error) {
	if run.RunID == "" {
		return nil, nil
	}
	file, err := os.Open(filepath.Join(run.Output, "sdk", "deliveries.jsonl"))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return readPiBehavior(selected, run.RunID, json.NewDecoder(file))
}

func readPiBehavior(selected replay.BehaviorSelection, executionID string, decoder *json.Decoder) ([]replay.BehaviorAssertion, error) {
	var assertions []replay.BehaviorAssertion
	for index := 1; ; index++ {
		var observed piproof.Observation
		if err := decoder.Decode(&observed); err != nil {
			if errors.Is(err, io.EOF) {
				return assertions, nil
			}
			return assertions, err
		}
		if observed.Type != piproof.ObservationType || selected.Assertions[observed.ID] == "" {
			continue
		}
		if observed.Detail == "" {
			return assertions, fmt.Errorf("pi: empty evidence for %s", observed.ID)
		}
		assertions = append(assertions, replay.BehaviorAssertion{
			ID: observed.ID, ExecutionID: executionID,
			Observation: fmt.Sprintf("sdk/deliveries.jsonl#record=%d", index),
		})
	}
}
