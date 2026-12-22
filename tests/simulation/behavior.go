package simulate

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/zoumo/agent-sdk-go/replay"
)

type behaviorObserver func(replay.BehaviorSelection, runResult) ([]replay.BehaviorAssertion, error)

var behaviorObservers = map[string]behaviorObserver{}

// A provider can register a collector in its own file. Registration runs
// during package initialization, before concurrent simulations start.
func registerBehaviorObserver(provider string, observe behaviorObserver) {
	if provider == "" || observe == nil || behaviorObservers[provider] != nil {
		panic("invalid or duplicate behavior observer for " + provider)
	}
	behaviorObservers[provider] = observe
}

func observeBehavior(selected replay.BehaviorSelection, revision string, run runResult, complete bool) (replay.BehaviorEvidence, error) {
	evidence := replay.BehaviorEvidence{
		BehaviorIdentity: selected.BehaviorIdentity,
		SDKRevision:      revision, Material: run.Material.identity(), ExecutionID: run.RunID, Complete: complete,
	}
	if run.RunID == "" {
		return evidence, nil
	}
	if selected.Case == "session.execution-failure" && (selected.Provider == "codex" || selected.Provider == "pi") {
		assertions, err := observeModelFailure(selected, run)
		evidence.Assertions = assertions
		return evidence, err
	}
	assertions, err := readDriverAssertions(selected, run)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
		if observe := behaviorObservers[selected.Provider]; observe != nil {
			assertions, err = observe(selected, run)
		}
	}
	extra := observations{runID: run.RunID}
	dir := filepath.Join(run.Output, "sdk")
	if err == nil {
		switch selected.Case {
		case "session.resume-with-context":
			err = extra.resumeConfiguration(selected, dir, run)
		case "tools.call-external-mcp":
			err = extra.observeAgent(selected, dir, "")
		}
	}
	assertions = append(assertions, extra.assertions...)
	evidence.Assertions = assertions
	return evidence, err
}

func readDriverAssertions(selected replay.BehaviorSelection, run runResult) ([]replay.BehaviorAssertion, error) {
	var entries []struct {
		replay.BehaviorRef
		ID          string `json:"id"`
		Observation string `json:"observation"`
	}
	err := readJSON(filepath.Join(run.Output, "sdk", "behavior-assertions.json"), &entries)
	if err != nil {
		return nil, err
	}
	var assertions []replay.BehaviorAssertion
	for _, entry := range entries {
		// Only the SDK event and native trace collectors can establish these
		// observations. Driver receipts cannot substitute for them.
		switch entry.ID {
		case "native-lifecycle", "execution-failure", "execution-start", "execution-end", "agent-message", "resume-model", "resume-effort", "absolute-cwd", "headless-start":
			continue
		}
		if entry.BehaviorRef == selected.BehaviorRef {
			assertions = append(assertions, replay.BehaviorAssertion{
				ID: entry.ID, ExecutionID: run.RunID, Observation: entry.Observation,
			})
		}
	}
	return assertions, nil
}
