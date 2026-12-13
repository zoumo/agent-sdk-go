# Background work consumer recordings

The catalog has no official driver binding for these specific native timelines.
Use the consumer recorder and strict mock for external evidence. The native
driver below calls JSON-RPC or stream-JSON directly. The SDK simulation and
adapter tests provide separate evidence for the Go contracts.

| Scenario | Native assertions |
| --- | --- |
| `codex-cross-turn` | Originating Turn completes with its command still active. The late command result retains the original thread, Turn, item, output and exit code. |
| `codex-terminal-stop` | A and B have distinct process IDs in the native list. Native terminate targets A during foreground work. A reaches its stop terminal, B stays listed and completes naturally, and the foreground emits its marker and completes. |
| `claude-bash-idle` | A background Bash call returns. The foreground becomes Idle while the same task remains listed. The matching task reaches its terminal, the list clears, and the automatic continuation reaches Running and settles. |
| `claude-bash-stop` | Stop targets one of two live Bash tasks during foreground Bash. A stops, B remains listed and completes naturally, and the foreground completes with its marker. |
| `claude-agent-stop` | The same targeted stop flow with two native background Agent tasks and separate foreground Bash. |

## Collect and verify

Use Codex CLI 0.177.3 or Claude Code 2.1.341 and `group/worker`. Use an isolated
Codex configuration with just the selected Magpie provider and an isolated
Claude configuration with just its model endpoint and credentials. Set
`CLAUDE_CODE_SUBAGENT_MODEL=group/worker` for the Agent scenario during
`prepare`. Keep configuration and evidence in private storage. For reproducible
input use an empty, disposable project with no project instructions.

Create a consumer plan per scenario with the matching `agentType`, the scenario
name as `caseId`, `driverProfile: "consumer"`, `model: "group/worker"`, and the
absolute `project` path. The plan schema and credential handling are in the
[consumer recording guide](../../../replay/docs/consumer-recording.md).

```sh
umask 077
agent-replay prepare --agent "$provider" --plan "$plan" --fixture-dir "$fixture"
python3 tests/simulation/external/background.py "$scenario" \
  "$fixture/runtime/routes/record.json" "$evidence/record.jsonl" "$native_cli"
agent-replay export --fixture-dir "$fixture" --output "$evidence/export"
python3 tests/simulation/external/background.py "$scenario" \
  "$fixture/runtime/routes/mock.json" "$evidence/mock.jsonl"
```

Keep the driver output alongside the launcher receipts. For record, require
`publicationCommitted: true`. For mock, follow the final receipt to the
connection report and require `fullConsumption`, `clientEOF` and
`cleanupComplete`. Compare the material identity and hashes against the export.
A business check failure or credential quarantine invalidates the attempt.
Release the fixture after retaining the reviewed evidence.

For SDK simulation, use the external export selector from the
[simulation runbook](../README.md). A native stop receipt alone grants no
unified cancellation authority for Codex terminals.
