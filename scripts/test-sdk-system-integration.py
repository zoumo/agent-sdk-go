"""Run one of the SDK's opt-in installed Agent CLI scenarios."""

import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
from typing import NamedTuple


class Scenario(NamedTuple):
    package: str
    test: str
    executable_env: str
    opt_in: tuple[str, ...] = ()
    required_env: tuple[str, ...] = ()


CODEX = "./client/codex/tests/e2e"
CLAUDE = "./client/claude/tests/e2e"
CLAUDE_ADAPTER = "./agent/claude/tests/e2e"
CLAUDE_MODEL_OPT_IN = ("CLAUDE_E2E", "SDK_REAL_AGENT_E2E")
ANTIGRAVITY_ADAPTER = "./agent/antigravity/tests/e2e"
PI_ADAPTER = "./agent/pi/tests/e2e"
SCENARIOS = {
    "codex": {
        "stdio": Scenario(CODEX, "TestStdioLifecycleHistory", "CODEX_E2E_CLI", ("CODEX_E2E_STDIO",)),
        "interactions": Scenario(CODEX, "TestStdioInteractionsInterrupt", "CODEX_E2E_CLI",
                                 ("CODEX_E2E_INTERACTIONS",)),
        "websocket": Scenario(CODEX, "TestWebSocketLifecycleHistory", "CODEX_E2E_CLI", ("CODEX_E2E_WEBSOCKET",)),
        "modern-mcp": Scenario("./agent/codex/tests/e2e", "TestCodexModernMCP", "CODEX_E2E_CLI",
                               ("CODEX_E2E_MODERN_MCP",)),
    },
    "claude": {
        "initialization": Scenario(CLAUDE, "TestCLIInitialization", "CLAUDE_E2E_CLI", ("CLAUDE_E2E",)),
        "assigned-session": Scenario(CLAUDE, "TestNativeAssignedSessionIdentityAcrossFirstTurn", "CLAUDE_E2E_CLI",
                                     CLAUDE_MODEL_OPT_IN, ("CLAUDE_E2E_MODEL",)),
        "unified-open": Scenario(CLAUDE_ADAPTER, "TestUnifiedOpenBeforeInput", "CLAUDE_E2E_CLI",
                                 CLAUDE_MODEL_OPT_IN, ("CLAUDE_E2E_MODEL",)),
        "max-turns": Scenario(CLAUDE_ADAPTER, "TestUnifiedMaxTurnsFailure", "CLAUDE_E2E_CLI",
                              CLAUDE_MODEL_OPT_IN, ("CLAUDE_E2E_MODEL",)),
        "subagent-relationship": Scenario(CLAUDE, "TestNativeSubagentRelationship341", "CLAUDE_E2E_CLI",
                                          CLAUDE_MODEL_OPT_IN, ("CLAUDE_E2E_MODEL",)),
        "resume": Scenario(CLAUDE_ADAPTER, "TestUnifiedResumeIdentityWithoutInput", "CLAUDE_RESUME_E2E_CLI",
                           CLAUDE_MODEL_OPT_IN,
                           ("CLAUDE_RESUME_E2E_CONFIG_DIR", "CLAUDE_RESUME_E2E_CWD", "CLAUDE_RESUME_E2E_SESSION_ID")),
        "mcp": Scenario(CLAUDE_ADAPTER, "TestClaudeNativeMCPMatrix", "CLAUDE_E2E_CLI",
                        CLAUDE_MODEL_OPT_IN, ("CLAUDE_MCP_E2E_VERSION",)),
    },
    "antigravity": {
        "mcp": Scenario(ANTIGRAVITY_ADAPTER, "TestAntigravityNativeMCPMatrix", "ANTIGRAVITY_E2E_CLI",
                        ("ANTIGRAVITY_E2E", "SDK_REAL_AGENT_E2E"), ("ANTIGRAVITY_MCP_E2E_VERSION",)),
    },
    "pi": {
        "queue-modes": Scenario("./client/pi/tests/e2e", "TestOfficialPiQueueModes", "PI_E2E_CLI"),
        "silent-inject": Scenario(PI_ADAPTER, "TestOfficialPiSilentInject", "PI_E2E_CLI"),
        "interactions": Scenario(PI_ADAPTER, "TestOfficialPiInteractions", "AGENT_SDK_TEST_PI_CLI"),
        "mcp": Scenario(PI_ADAPTER, "TestOfficialPiSessionMCP", "AGENT_SDK_TEST_PI_CLI"),
        "environment": Scenario(PI_ADAPTER, "TestOfficialPiSessionEnvironment", "AGENT_SDK_TEST_PI_CLI"),
        "process-exit": Scenario(PI_ADAPTER, "TestOfficialPiSessionProcessExit", "AGENT_SDK_TEST_PI_CLI"),
    },
}


def result(status, detail, code):
    print(f"SDK system integration: status={status} ({detail})", flush=True)
    return code


def run_scenario(scenario):
    if os.environ.get("CI"):
        return result("untriggered", "installed Agent CLI checks are disabled in CI", 3)
    missing_opt_in = [f"{key}=1" for key in scenario.opt_in if os.environ.get(key) != "1"]
    if missing_opt_in:
        return result("untriggered", f"set {' and '.join(missing_opt_in)} to opt in", 3)

    executable = Path(os.environ.get(scenario.executable_env, ""))
    if not (executable.is_absolute() and executable.is_file() and os.access(executable, os.X_OK)):
        return result("missing-config", f"set {scenario.executable_env} to an absolute executable file", 2)
    missing = [key for key in scenario.required_env if not os.environ.get(key)]
    if missing:
        return result("missing-config", f"set {', '.join(missing)}", 2)

    command = [
        os.environ.get("GO") or "go", "test", "-json", "-count=1",
        "-run", f"^{scenario.test}$", scenario.package,
    ]
    saw_pass = False
    skipped = []
    try:
        with subprocess.Popen(command, stdout=subprocess.PIPE, text=True) as process:
            for line in process.stdout:
                event = json.loads(line)
                if "Output" in event:
                    print(event["Output"], end="", flush=True)
                test = event.get("Test", "")
                if test == scenario.test and event["Action"] == "pass":
                    saw_pass = True
                if (test == scenario.test or test.startswith(scenario.test + "/")) and event["Action"] == "skip":
                    skipped.append(test)
            code = process.wait()
    except OSError as error:
        return result("failed", str(error), 1)

    if code:
        return result("failed", "go test returned a failure", code if code > 0 else 128 - code)
    if skipped:
        return result("untriggered", f"skipped: {', '.join(skipped)}", 3)
    if not saw_pass:
        return result("untriggered", "Go did not report a result for the selected test", 3)
    return result("passed", scenario.test, 0)


def main():
    choices = "; ".join(f"{provider}: {', '.join(scenarios)}" for provider, scenarios in SCENARIOS.items())
    parser = argparse.ArgumentParser(
        prog="mise run sdk:test:system-integration --",
        description=__doc__,
        epilog=f"Scenarios: {choices}",
    )
    parser.add_argument("provider", choices=SCENARIOS)
    parser.add_argument("scenario")
    args = parser.parse_args()
    scenario = SCENARIOS[args.provider].get(args.scenario)
    if scenario is None:
        parser.error(f"{args.provider} scenarios: {', '.join(SCENARIOS[args.provider])}")

    print(f"SDK system integration: {args.provider}/{args.scenario} {scenario.package} {scenario.test}", flush=True)
    return run_scenario(scenario)


if __name__ == "__main__":
    sys.exit(main())
