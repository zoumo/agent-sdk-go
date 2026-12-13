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


def claude_initialize(peer, forward_children=False):
    request = {"subtype": "initialize", "hooks": {}}
    if forward_children:
        request["forwardSubagentText"] = True
    peer.send({"type": "control_request", "request_id": "initialize", "request": request})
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


def claude_stop(peer, tool, gate=None, record=False):
    child = tool == "Agent"
    claude_initialize(peer, forward_children=child)
    if child:
        command_a, command_b = (f"python3 {gate}/hold.py {label}" for label in ("A", "B"))
        prompt = ("Launch two Agent tools in parallel with run_in_background=true, generic general-purpose "
                  "subagent and model inherited. Description BG06-A and BG06-B respectively. "
                  f"Tell A to run exactly `{command_a}` with Bash, and B exactly `{command_b}` "
                  "with Bash. Each runs the command once in the foreground and returns its output. "
                  "The parent must then start its own foreground Bash with description BG06-FG and "
                  "exact command sleep 10 without background. After foreground Bash succeeds reply "
                  "BG06_FOREGROUND_OK. Do not poll, stop or wait for the subagents.")
    else:
        prompt = ("Start two Bash tools in parallel with run_in_background=true. "
                  "A: description BG06-A, exact command sleep 45. "
                  "B: description BG06-B, exact command sleep 55. After both tools return, "
                  "Use foreground Bash with description BG06-FG and exact command sleep 10. "
                  "After it succeeds, reply BG06_FOREGROUND_OK. Do not poll or stop either background task.")
    follow = ("Use foreground Bash with description BG06-FG and exact command sleep 10. "
              "After it succeeds, reply BG06_FOREGROUND_OK.")
    claude_prompt(peer, prompt)
    permitted = {"sleep 10", "sleep 45", "sleep 55"}
    if child:
        permitted = {"sleep 10", command_a, command_b}
    ids = {}
    tasks = {}
    outcomes = {}
    members = set()
    sent = acknowledged = foreground_started = foreground_output = foreground_done = isolated = retried = False
    expected_task = "local_bash" if tool == "Bash" else "local_agent"
    released = False
    while not (acknowledged and isolated and foreground_done and outcomes.get("BG06-B") and not members):
        frame = peer.receive()
        subtype = frame.get("subtype")
        if frame.get("type") == "control_request" and frame.get("request", {}).get("subtype") == "can_use_tool":
            request = frame["request"]
            fields = request.get("input", {})
            allowed = request.get("tool_name") == "Bash" and fields.get("command") in permitted
            permission = ({"behavior": "allow", "updatedInput": fields}
                          if allowed else {"behavior": "deny", "message": "Outside fixture tools"})
            peer.send({"type": "control_response", "response": {"subtype": "success",
                       "request_id": frame["request_id"], "response": permission}})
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
        if child and record and foreground_done and isolated and not released:
            (gate / "release").touch(exist_ok=False)
            released = True
        if foreground_started and len(tasks) == 2 and set(tasks.values()) <= members and not sent:
            check(len(set(tasks.values())) == 2, "A and B have distinct native identities")
            peer.send({"type": "control_request", "request_id": "stop-A",
                       "request": {"subtype": "stop_task", "task_id": tasks["BG06-A"][0]}})
            sent = True
    print("B remained listed after A stopped and native list later cleared", flush=True)


def pi_bash(peer, os_evidence):
    peer.send({"id": "1", "type": "get_state"})
    state = peer.until(lambda frame: frame.get("type") == "response" and frame.get("id") == "1")
    check(state.get("success") and state.get("data", {}).get("model", {}).get("id") == "group/worker",
          "Pi reported the group/worker model through the fixture route")
    for ordinal, (request, shell) in enumerate((
        ("ordinary", "/bin/sleep 3"),
        ("detached", "/bin/sleep 17.0606 </dev/null >/dev/null 2>&1 &"),
    ), start=2):
        request_id = str(ordinal)
        prompt = (f"Use the bash tool once with the exact command `{shell}`. "
                  "When the tool returns, reply BG06_PI_OK. Do not run any other commands.")
        peer.send({"id": request_id, "type": "prompt", "message": prompt, "streamingBehavior": "steer"})
        acknowledged = False
        tool_id = ""
        finished = False
        while True:
            frame = peer.receive()
            event = frame.get("type")
            if event == "response" and frame.get("id") == request_id:
                acknowledged = frame.get("success") is True
                check(acknowledged, f"{request} prompt acknowledged")
            if event == "tool_execution_start":
                check(not tool_id and frame["toolName"] == "bash" and frame["args"]["command"] == shell,
                      f"exact {request} Bash call")
                tool_id = frame["toolCallId"]
            if event == "tool_execution_end" and tool_id and frame["toolCallId"] == tool_id:
                check(not frame.get("isError"), f"{request} Bash returned")
                finished = True
            if event == "agent_settled":
                check(acknowledged and finished and not frame.get("aborted"),
                      f"{request} tool result precedes agent_settled")
                if os_evidence and request == "detached":
                    observe_pi_detached(os_evidence)
                break


def observe_pi_detached(evidence):
    # The unique fixture command has bounded lifetime. OS facts are written
    # directly to a separate file and never sent to Replay.
    def process_rows():
        rows = subprocess.check_output(["ps", "-axo", "pid=,ppid=,command="], text=True)
        return [tuple(map(int, line.split(maxsplit=2)[:2])) for line in rows.splitlines()
                if len(line.split(maxsplit=2)) == 3
                and line.split(maxsplit=2)[2] == "/bin/sleep 17.0606"]

    with evidence.open("x") as out:
        now = time.monotonic()
        rows = process_rows()
        print(json.dumps({"observation": "at-agent-settled", "processes": rows}), file=out, flush=True)
        check(len(rows) == 1 and rows[0][1] == 1, "detached process was reparented and alive after agent_settled")
        pid = rows[0][0]
        while rows and time.monotonic() - now < 22:
            time.sleep(0.25)
            rows = [row for row in process_rows() if row[0] == pid]
        print(json.dumps({"observation": "after-natural-exit", "pid": pid,
                          "remaining": rows, "elapsedSeconds": time.monotonic() - now}), file=out, flush=True)
        check(not rows, "detached process exited naturally")


def antigravity_async(peer, cwd):
    def rpc(request, method, **params):
        peer.send({"jsonrpc": "2.0", "id": request, "method": method, "params": params})

    rpc(1, "initialize", protocolVersion=1,
        clientInfo={"name": "background-fixture", "version": "1"})
    init = peer.response(1)
    check(init.get("protocolVersion") == 1 and init.get("agentInfo", {}).get("version") == "1.5.27",
          "Antigravity 1.5.27 ACP v1")
    rpc(2, "authenticate", methodId="gemini-api-key")
    peer.response(2)
    rpc(3, "session/new", cwd=cwd, mcpServers=[])
    session = peer.response(3)["sessionId"]
    prompt = ("Only run the exact command `sleep 24` once via run_command with WaitMsBeforeAsync=1000 "
              "and NotificationTimeoutSeconds=5. Immediately respond STARTED after it returns control. "
              "Do not wait, poll or run other commands. If later notified of completion reply DONE only.")
    rpc(4, "session/prompt", sessionId=session, prompt=[{"type": "text", "text": prompt}])

    tool_id = ""
    output_before_completion = completed = allowed = False
    while True:
        frame = peer.receive()
        params = frame.get("params", {})
        method = frame.get("method")
        if frame.get("id") == 4 and not method:
            check(completed and output_before_completion and frame.get("result", {}).get("stopReason") == "end_turn",
                  "async output preceded tool completion and tool completion preceded end_turn")
            return
        if method == "session/request_permission":
            tool = params["toolCall"]
            args = tool.get("rawInput") or tool["args"]
            choice = next((x for x in params["options"] if x["kind"] == "allow_once"), None)
            check(not allowed and choice is not None and tool.get("name") == "run_command"
                  and args["CommandLine"] == "sleep 24" and args["WaitMsBeforeAsync"] == 1000
                  and args["NotificationTimeoutSeconds"] == 5, "only the bounded async sleep was approved")
            peer.send({"jsonrpc": "2.0", "id": frame["id"], "result": {"outcome":
                       {"outcome": "selected", "optionId": choice["optionId"]}}})
            allowed = True
        if method != "session/update" or params.get("sessionId") != session:
            continue
        update = params["update"]
        kind = update["sessionUpdate"]
        if kind == "tool_call":
            tool = update.get("rawInput") or update.get("args", {})
            check(not tool_id and update.get("kind") == "execute" and tool.get("CommandLine") == "sleep 24",
                  "one native async command started")
            tool_id = update["toolCallId"]
        if kind == "agent_message_chunk" and tool_id and not completed:
            output_before_completion |= bool(update.get("content", {}).get("text", "").strip())
        if kind == "tool_call_update" and tool_id and update.get("toolCallId") == tool_id:
            if update.get("status") in ("completed", "failed"):
                check(update["status"] == "completed", "same async command completed")
                completed = True


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("scenario", choices=("codex-cross-turn", "codex-terminal-stop", "claude-bash-idle",
                                                   "claude-bash-stop", "claude-agent-stop", "pi-bash", "antigravity-async"))
    parser.add_argument("route", type=Path)
    parser.add_argument("evidence", type=Path)
    parser.add_argument("native", nargs="*")
    parser.add_argument("--gate-dir", type=Path)
    parser.add_argument("--os-evidence", type=Path)
    parser.add_argument("--settings", type=Path)
    args = parser.parse_args()
    if args.scenario == "claude-agent-stop" and (not args.gate_dir or not args.gate_dir.is_absolute()):
        parser.error("claude-agent-stop requires an absolute --gate-dir shared by record and mock")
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
                if args.scenario == "claude-agent-stop":
                    args.gate_dir.mkdir(mode=0o700)
                    (args.gate_dir / "hold.py").write_text(
                        "from pathlib import Path\n"
                        "import sys, time\n"
                        "gate = Path(__file__).with_name('release')\n"
                        "for _ in range(320):\n"
                        "    if gate.is_file():\n"
                        "        print('BG06_CHILD_' + sys.argv[1])\n"
                        "        break\n"
                        "    time.sleep(0.25)\n"
                        "else:\n"
                        "    sys.exit('fixture gate timed out')\n"
                    )
                    native += ["--tools", "Bash,Agent", "--allowedTools", "Bash(sleep 10)",
                               f"Bash(python3 {args.gate_dir}/hold.py A)",
                               f"Bash(python3 {args.gate_dir}/hold.py B)", "Agent"]
                else:
                    native += ["--tools", "Bash", "--allowedTools",
                               "Bash(sleep 10)", "Bash(sleep 45)", "Bash(sleep 55)"]
        elif args.scenario == "pi-bash":
            if not args.os_evidence:
                parser.error("pi-bash recording requires a separate --os-evidence file")
            native = [args.native[0], "--", "--mode", "rpc", "--provider", "worker-fixture", "--model", "group/worker",
                      "--no-session", "--no-extensions", "--no-skills", "--no-context-files", "--no-prompt-templates"]
        elif args.scenario == "antigravity-async":
            if not args.settings or not args.settings.is_file():
                parser.error("antigravity-async requires the Magpie settings file")
            native = [args.native[0], "--", "--settings", str(args.settings), "--model", "magpie/group/worker",
                      "acp", "--stdio", "--disable-telemetry"]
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
            if args.scenario == "antigravity-async":
                antigravity_async(peer, route["protocolCwd"])
            elif args.scenario == "pi-bash":
                pi_bash(peer, args.os_evidence if route["action"] == "record" else None)
            elif args.scenario == "claude-bash-idle":
                claude_bash_idle(peer)
            elif is_claude:
                claude_stop(peer, "Bash" if args.scenario == "claude-bash-stop" else "Agent",
                            args.gate_dir, route["action"] == "record")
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
