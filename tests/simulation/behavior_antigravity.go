package simulate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/zoumo/agent-sdk-go/replay"
)

func init() {
	registerBehaviorObserver("antigravity", antigravityBehaviorAssertions)
}

func antigravityBehaviorAssertions(selected replay.BehaviorSelection, run runResult) ([]replay.BehaviorAssertion, error) {
	file, err := os.Open(filepath.Join(run.Output, "sdk", "deliveries.jsonl"))
	if err != nil {
		return nil, err
	}
	defer file.Close()

	decoder := json.NewDecoder(file)
	var assertions []replay.BehaviorAssertion
	var transport string
	for index := 0; ; index++ {
		var row struct {
			Checks       []string `json:"behaviorChecks"`
			MCPTransport string   `json:"mcpTransport"`
		}
		if err := decoder.Decode(&row); err != nil {
			if !errors.Is(err, io.EOF) {
				return nil, err
			}
			break
		}
		if row.MCPTransport != "" {
			transport = row.MCPTransport
		}
		for _, check := range row.Checks {
			if _, required := selected.Assertions[check]; required {
				assertions = append(assertions, replay.BehaviorAssertion{
					ID: check, ExecutionID: run.RunID,
					Observation: fmt.Sprintf("sdk/deliveries.jsonl#/%d/behaviorChecks", index),
				})
			}
		}
	}
	if selected.Case == "tools.call-external-mcp" {
		expected := selected.Variant
		if expected == "streamable-http" {
			expected = "http"
		}
		if transport != expected {
			return nil, fmt.Errorf("antigravity: observed MCP transport %q for %s", transport, selected.BehaviorRef)
		}
	}
	return assertions, nil
}
