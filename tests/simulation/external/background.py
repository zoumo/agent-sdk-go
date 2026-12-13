#!/usr/bin/env python3
"""Run a native background scenario through an agent-replay consumer route."""

import argparse
import json
import os
from pathlib import Path
import selectors
import shlex
import signal
import subprocess
import time


class Peer:
    def __init__(self, child):
        self.child = child
        self.pending = bytearray()
        self.deadline = time.monotonic() + 120
        self.reader = selectors.DefaultSelector()
        self.reader.register(child.stdout, selectors.EVENT_READ)

    def send(self, frame):
        self.child.stdin.write((json.dumps(frame) + "\n").encode())
        self.child.stdin.flush()

    def rpc(self, request_id, method, **params):
        self.send({"id": request_id, "method": method, "params": params})

    def receive(self):
        while b"\n" not in self.pending:
            if not self.reader.select(timeout=max(0, self.deadline - time.monotonic())):
                raise RuntimeError("timed out waiting for native frame")
            chunk = os.read(self.child.stdout.fileno(), 65536)
            if not chunk:
                raise EOFError
            self.pending.extend(chunk)
        line, _, self.pending = self.pending.partition(b"\n")
        return json.loads(line)

    def until(self, predicate):
        while True:
            frame = self.receive()
            if predicate(frame):
                return frame

    def response(self, request_id):
        return self.until(lambda frame: frame.get("id") == request_id)["result"]

    def finish(self):
        self.child.stdin.close()
        try:
            while True:
                self.receive()
        except EOFError:
            if self.pending:
                raise RuntimeError("incomplete final native frame")
        finally:
            self.reader.close()


def check(condition, name):
    if not condition:
        raise RuntimeError(name)
    print(name, flush=True)


def shell_command(item):
    command = item.get("command", "")
    parts = shlex.split(command)
    if len(parts) == 3 and parts[1] in ("-c", "-lc"):
        return parts[2]
    return command


def codex(peer, cwd, stop):
    peer.rpc(1, "initialize", clientInfo={"name": "background-fixture", "version": "1"},
             capabilities={"experimentalApi": True})
    peer.response(1)
    peer.send({"method": "initialized"})
    peer.rpc(2, "thread/start", cwd=cwd, model="group/worker", approvalPolicy="never",
             sandbox="read-only", ephemeral=True)
    thread = peer.response(2)["thread"]["id"]

    def turn(request_id, prompt):
        peer.rpc(request_id, "turn/start", threadId=thread, input=[{"type": "text", "text": prompt}])

    def event(frame, method, turn_id):
        params = frame.get("params", {})
        return (frame.get("method") == method and params.get("threadId") == thread
                and (params.get("turnId") or params.get("turn", {}).get("id")) == turn_id)

    if stop:
        turn(3, "Use exec_command twice, as two separate tool calls, both with yield_time_ms=1000. "
                "First run exactly sleep 50. Then run exactly sleep 57. "
                "Do not wait or poll these commands. Respond READY.")
        commands = ("sleep 50", "sleep 57")
    else:
        turn(3, "Use exec_command exactly once to run sleep 25; printf CROSS_TURN_OUTPUT "
                "with yield_time_ms=1000. Do not wait or poll this command. Respond READY.")
        commands = ("sleep 25; printf CROSS_TURN_OUTPUT",)

    # Notifications may precede the turn/start response.
    started = {}
    completed = []
    first = None
    while True:
        frame = peer.receive()
        params = frame.get("params", {})
        item = params.get("item", {})
        if frame.get("id") == 3:
            first = frame["result"]["turn"]["id"]
        command = shell_command(item)
        if frame.get("method") == "item/started" and command in commands:
            started[command] = (params["threadId"], params["turnId"], item["id"])
        if frame.get("method") == "item/completed" and item.get("type") == "commandExecution":
            completed.append(item["id"])
        if first and event(frame, "turn/completed", first):
            check(params["turn"]["status"] == "completed", "first turn completed successfully")
            break
    check(set(started) == set(commands), "expected commands started")
    check(all((t, turn_id) == (thread, first) and item not in completed
              for t, turn_id, item in started.values()), "commands outlived their originating turn")

    a = started[commands[0]][2]
    if not stop:
        late = peer.until(lambda frame: event(frame, "item/completed", first)
                          and frame["params"]["item"]["id"] == a)["params"]["item"]
        check(late.get("exitCode") == 0 and "CROSS_TURN_OUTPUT" in late.get("aggregatedOutput", ""),
              "late output and exit code delivered on original turn and item")
        return

    b = started[commands[1]][2]

    def list_terminals(request_id):
        peer.rpc(request_id, "thread/backgroundTerminals/list", threadId=thread, limit=20)
        result = peer.response(request_id)
        check(not result.get("nextCursor"), "complete native terminal list")
        return {item["itemId"]: item["processId"] for item in result["data"]}

    listed = list_terminals(4)
    check(set(listed) == {a, b} and len(set(listed.values())) == 2, "native list contains distinct A and B")
    turn(5, "Run exactly sleep 7 in exec_command with yield_time_ms=10000. Then reply FRONTEND_OK.")
    second = peer.response(5)["turn"]["id"]
    peer.until(lambda frame: event(frame, "item/started", second)
               and shell_command(frame["params"]["item"]) == "sleep 7")
    peer.rpc(6, "thread/backgroundTerminals/terminate", threadId=thread, processId=listed[a])
    acknowledged = False
    stopped = False
    foreground = False
    foreground_done = False
    while not (acknowledged and stopped):
        frame = peer.receive()
        if frame.get("id") == 6:
            acknowledged = frame["result"]["terminated"]
            check(acknowledged, "native terminate acknowledged")
        if event(frame, "item/completed", first) and frame["params"]["item"]["id"] == a:
            stopped = frame["params"]["item"].get("exitCode") == -1
            check(stopped, "A native stop terminal")
        if event(frame, "item/completed", second):
            item = frame["params"]["item"]
            foreground |= item.get("type") == "agentMessage" and "FRONTEND_OK" in item.get("text", "")
        foreground_done |= event(frame, "turn/completed", second)
    check(not foreground_done and not foreground, "foreground remained active through A stop")
    # Use the recorded list response as an independent liveness observation.
    peer.rpc(7, "thread/backgroundTerminals/list", threadId=thread, limit=20)
    b_done = False
    b_listed = False
    while not (foreground_done and b_done and b_listed):
        frame = peer.receive()
        params = frame.get("params", {})
        item = params.get("item", {})
        if frame.get("id") == 7:
            result = frame["result"]
            members = {entry["itemId"]: entry["processId"] for entry in result["data"]}
            b_listed = b in members and members[b] == listed[b] and a not in members and not result.get("nextCursor")
            check(b_listed, "B still listed after A stop")
        if event(frame, "item/completed", second):
            foreground |= item.get("type") == "agentMessage" and "FRONTEND_OK" in item.get("text", "")
        if event(frame, "turn/completed", second):
            foreground_done = params["turn"]["status"] == "completed"
            check(foreground and foreground_done, "foreground produced output and completed after A stop")
        if event(frame, "item/completed", first) and item["id"] == b:
            b_done = item.get("exitCode") == 0
            check(b_done, "B completed naturally")
    check(not list_terminals(8), "native list cleared")


def claude_initialize(peer):
    peer.send({"type": "control_request", "request_id": "initialize",
               "request": {"subtype": "initialize", "hooks": {}}})
    ack = peer.until(lambda frame: frame.get("type") == "control_response"
                     and frame.get("response", {}).get("request_id") == "initialize")
    check(ack["response"]["subtype"] == "success", "Claude initialize acknowledged")


def claude_prompt(peer, prompt):
    peer.send({"type": "user", "session_id": "", "parent_tool_use_id": None,
               "message": {"role": "user", "content": prompt}})


def claude_bash_idle(peer):
    claude_initialize(peer)
    prompt = ("Use Bash exactly once with command sleep 22, description BG06-IDLE, "
              "and run_in_background=true. Reply READY as soon as Bash returns. "
              "Do not poll the task, use other tools, or start other work.")
    claude_prompt(peer, prompt)

    tool_id = ""
    task = None
    members = set()
    returned = idle = terminal = cleared = resumed = False
    while not resumed:
        frame = peer.receive()
        subtype = frame.get("subtype")
        if subtype == "init":
            check(frame.get("claude_code_version") == "2.1.341"
                  and frame.get("model") == "group/worker", "Claude 2.1.341 group/worker")
        if frame.get("type") in ("assistant", "user"):
            for block in frame["message"]["content"]:
                if not isinstance(block, dict):
                    continue
                if block.get("type") == "tool_use":
                    fields = block.get("input", {})
                    check(not tool_id and block.get("name") == "Bash" and fields.get("command") == "sleep 22"
                          and fields.get("run_in_background") is True, "one background Bash call")
                    tool_id = block["id"]
                if block.get("type") == "tool_result" and tool_id and block.get("tool_use_id") == tool_id:
                    check(not block.get("is_error"), "Bash returned successfully")
                    returned = True
        if subtype == "task_started" and tool_id and frame.get("tool_use_id") == tool_id:
            check(frame.get("task_type") == "local_bash" and frame.get("is_backgrounded") is True,
                  "native Bash background task started")
            task = (frame["task_id"], frame["run_id"])
        if subtype == "background_tasks_changed":
            members = {(entry["task_id"], entry["run_id"]) for entry in frame["tasks"]}
            if terminal and not members:
                cleared = True
                print("native background list cleared", flush=True)
        if subtype == "session_state_changed":
            if frame["state"] == "idle" and returned and task in members and not terminal:
                idle = True
                print("foreground Idle while Bash task is listed", flush=True)
            if frame["state"] == "running" and cleared:
                resumed = True
                print("native automatic Running after Bash settled", flush=True)
        if subtype == "task_notification" and task == (frame.get("task_id"), frame.get("run_id")):
            check(idle and frame.get("status") == "completed" and frame.get("tool_use_id") == tool_id,
                  "same Bash task completed after foreground Idle")
            terminal = True
    final = peer.until(lambda frame: frame.get("type") == "result")
    check(final.get("subtype") == "success" and not final.get("is_error"), "automatic continuation settled")


def claude_stop(peer, tool):
    claude_initialize(peer)
    if tool == "Bash":
        start = ("Start two Bash tools in parallel with run_in_background=true. "
                 "A: description BG06-A, exact command sleep 45. "
                 "B: description BG06-B, exact command sleep 55.")
    else:
        start = ("Launch two general-purpose Agent tools in parallel with run_in_background=true "
                 "and the model inherited. Descriptions BG06-A and BG06-B respectively. "
                 "Instruct A to use Bash to run the exact command sleep 45, and B sleep 55, "
                 "in the foreground of their own subagents before replying. "
                 "If a child Bash returns an error, ask the child to retry the same command once.")
    follow = ("Use foreground Bash with description BG06-FG and exact command sleep 10. "
              "After it succeeds, reply BG06_FOREGROUND_OK.")
    claude_prompt(peer, start + " After both tools return, " + follow
                  + " Do not poll or stop either background task.")
    ids = {}
    tasks = {}
    outcomes = {}
    members = set()
    sent = acknowledged = foreground_started = foreground_output = foreground_done = isolated = retried = False
    expected_task = "local_bash" if tool == "Bash" else "local_agent"
    while not (acknowledged and isolated and foreground_done and outcomes.get("BG06-B") and not members):
        frame = peer.receive()
        subtype = frame.get("subtype")
        if frame.get("type") == "assistant" and not frame.get("parent_tool_use_id"):
            for block in frame["message"]["content"]:
                if block.get("type") == "tool_use":
                    fields = block["input"]
                    label = fields.get("description")
                    if label in ("BG06-A", "BG06-B"):
                        check(label not in ids and block["name"] == tool and fields.get("run_in_background") is True,
                              f"native background {tool} requested for {label}")
                        ids[label] = block["id"]
                    if label == "BG06-FG":
                        check(block["name"] == "Bash" and fields["command"] == "sleep 10"
                              and not fields.get("run_in_background"), "foreground Bash requested")
                        ids[label] = block["id"]
                if sent and block.get("type") == "text" and "BG06_FOREGROUND_OK" in block["text"]:
                    foreground_output = True
        if subtype == "task_started":
            for label, tool_id in ids.items():
                if frame.get("tool_use_id") != tool_id:
                    continue
                if label == "BG06-FG":
                    foreground_started = frame.get("is_backgrounded") is False
                else:
                    check(frame.get("task_type") == expected_task and frame.get("is_backgrounded") is True,
                          f"{label} started with the expected native task type")
                    tasks[label] = (frame["task_id"], frame["run_id"])
        if subtype == "task_notification":
            for label, task in tasks.items():
                if task == (frame.get("task_id"), frame.get("run_id")):
                    outcomes[label] = frame["status"]
                    expected = "stopped" if label == "BG06-A" else "completed"
                    check(sent and frame["status"] == expected and frame.get("tool_use_id") == ids[label],
                          f"{label} reached native {expected} terminal")
        if subtype == "background_tasks_changed":
            members = {(entry["task_id"], entry["run_id"]) for entry in frame["tasks"]}
            if outcomes.get("BG06-A") and tasks["BG06-A"] not in members and tasks["BG06-B"] in members:
                isolated = True
        if (subtype == "session_state_changed" and frame["state"] == "idle"
                and len(tasks) == 2 and not sent and not retried):
            claude_prompt(peer, follow)
            retried = True
        response = frame.get("response", {})
        if frame.get("type") == "control_response" and response.get("request_id") == "stop-A":
            acknowledged = response.get("subtype") == "success"
            check(acknowledged, "native stop_task acknowledged")
        if frame.get("type") == "result" and foreground_output and not foreground_done:
            foreground_done = frame.get("subtype") == "success" and not frame.get("is_error")
            check(foreground_done, "foreground produced output and completed after stop")
        if foreground_started and len(tasks) == 2 and set(tasks.values()) <= members and not sent:
            check(len(set(tasks.values())) == 2, "A and B have distinct native identities")
            peer.send({"type": "control_request", "request_id": "stop-A",
                       "request": {"subtype": "stop_task", "task_id": tasks["BG06-A"][0]}})
            sent = True
    print("B remained listed after A stopped and native list later cleared", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("scenario", choices=("codex-cross-turn", "codex-terminal-stop", "claude-bash-idle",
                                                   "claude-bash-stop", "claude-agent-stop"))
    parser.add_argument("route", type=Path)
    parser.add_argument("evidence", type=Path)
    parser.add_argument("native", nargs="*")
    args = parser.parse_args()
    route = json.loads(args.route.read_text())
    [connection] = route["connections"]
    command = [connection["command"], *connection["args"]]
    is_claude = args.scenario.startswith("claude-")
    if route["action"] == "record":
        if len(args.native) != 1:
            parser.error("record requires an absolute native CLI path")
        if is_claude:
            native = [args.native[0], "--", "-p", "--model", "group/worker", "--verbose",
                      "--input-format", "stream-json", "--output-format", "stream-json",
                      "--strict-mcp-config", "--permission-mode", "default",
                      "--permission-prompt-tool", "stdio"]
            if args.scenario == "claude-bash-idle":
                native += ["--tools", "Bash", "--allowedTools", "Bash(sleep 22)"]
            else:
                tools = "Bash,Agent" if args.scenario == "claude-agent-stop" else "Bash"
                native += ["--tools", tools, "--allowedTools", "Bash(sleep 10)", "Bash(sleep 45)", "Bash(sleep 55)"]
                if args.scenario == "claude-agent-stop":
                    native += ["Agent", "--forward-subagent-text"]
        else:
            native = [args.native[0], "--", "app-server", "-c", 'model_provider="magpie"']
    elif route["action"] == "mock" and not args.native:
        native = []
    else:
        parser.error("expected a record or mock route")
    env = {name: os.environ[name] for name in (route["runtimeEnv"] or []) if name in os.environ}
    env.update(route["env"])
    with args.evidence.open("xb") as receipt:
        result_flag = ["--result-fd", str(receipt.fileno())]
        # Record ends with --cmd; mock ends with the native argument delimiter.
        command[-1:-1] = result_flag
        child = subprocess.Popen(command + native, cwd=route["workspace"], env=env,
                                 stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                 start_new_session=True, pass_fds=(receipt.fileno(),))
        try:
            peer = Peer(child)
            if args.scenario == "claude-bash-idle":
                claude_bash_idle(peer)
            elif is_claude:
                claude_stop(peer, "Bash" if args.scenario == "claude-bash-stop" else "Agent")
            else:
                codex(peer, route["protocolCwd"], args.scenario == "codex-terminal-stop")
            peer.finish()
            check(child.wait(timeout=10) == 0, "Replay peer exited successfully")
        finally:
            if child.poll() is None:
                os.killpg(child.pid, signal.SIGTERM)
                try:
                    child.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    os.killpg(child.pid, signal.SIGKILL)
                    child.wait()


if __name__ == "__main__":
    main()
