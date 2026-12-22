package simulate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/mocktest"
	"github.com/zoumo/agent-sdk-go/replay"
)

const (
	piTestID        = "synthetic-pi"
	piTestExtension = "/replay/pi-extension/session.ts"
	piTestToken     = "replay-" + "00000000000000000000000000000000"
	piTestMCPTool   = "mcp__fixture__replay_token"
)

func TestPiAdmissionReplaysControlledConnections(t *testing.T) {
	cases := []struct {
		id, profile      string
		prompts, replies []string
	}{
		{"005", "active-input", []string{"Start work", "During work"}, nil},
		{"006", "fixture-tools", []string{"Read and write"}, []string{"Done"}},
		{"008", "approval", []string{"Deny write"}, []string{"Done"}},
		{"009", "approval", []string{"Allow write"}, []string{"Done"}},
		{"010", "approval", []string{"Allow command"}, []string{"Done"}},
		{"011", "approval", []string{"Deny command"}, []string{"Done"}},
		{"031", "session-close", []string{"Reply Ready"}, []string{"Ready"}},
		{"043", "main-history-read", []string{"First input", "Second input"}, []string{"quartz", "indigo"}},
		{"044", "ordinary-resume", []string{"Remember marble-river-617", "Recall it"}, []string{"Ready", "marble-river-617"}},
		{"045", "additional-system-prompt", []string{"Give the required reply", "Give the required reply"}, []string{"CEDAR_OPEN_045", "WILLOW_RESUME_045"}},
		{"046", "mcp-stdio", []string{"Call replay_token"}, []string{piTestToken}},
		{"047", "mcp-streamable-http", []string{"Call replay_token"}, []string{piTestToken}},
		{"065", "execution-failure", []string{failurePrompt}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			newProcess := tc.id == "044" || tc.id == "045"
			mcp := tc.id == "046" || tc.id == "047"
			approval := tc.profile == "approval"
			main := newPiFrames(mcp || approval)
			main.mcp = mcp
			var probe *piFrames
			switch {
			case tc.id == "005":
				main.prompt(tc.prompts[0], "started")
				main.event(map[string]any{"type": "message_start", "message": map[string]any{"role": "assistant"}})
				main.event(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": "Working"}})
				// A native rejection after a full write still satisfies 005.
				main.prompt(tc.prompts[1], "")
			case tc.id == "006":
				main.prompt(tc.prompts[0], "started")
				main.toolStart("read", "read", map[string]any{"path": "numbers.txt"})
				main.toolEnd("read", "read", "7\n11", false)
				main.toolStart("write", "write", map[string]any{"path": "summary.txt", "content": "total=18\n"})
				main.toolEnd("write", "write", "Successfully wrote to summary.txt", false)
				main.finish(tc.replies[0])
			case tc.id == "065":
				main = &piFrames{}
				main.command("get_state", nil, map[string]any{
					"sessionId": piTestID,
					"model":     map[string]any{"provider": "fixture065", "id": "group/free-worker"},
				})
				main.prompt(tc.prompts[0], "started")
				main.event(map[string]any{"type": "turn_start"})
				main.event(map[string]any{"type": "message_end", "message": map[string]any{"role": "user", "content": piTextBlocks(tc.prompts[0])}})
				message := map[string]any{
					"role": "assistant", "content": []any{}, "stopReason": "error",
					"errorMessage": fmt.Sprintf(`400: {"message":%q,"type":"invalid_request_error","code":"invalid_request"}`, failureMarker),
					"provider":     failureProvider, "model": failureModel,
				}
				main.event(map[string]any{"type": "message_end", "message": message})
				main.event(map[string]any{"type": "turn_end", "message": message})
				main.event(map[string]any{"type": "agent_end", "messages": []any{message}})
				main.event(map[string]any{"type": "agent_settled", "aborted": false})
			case approval:
				main.prompt(tc.prompts[0], "started")
				main.approval(tc.id)
				main.finish(tc.replies[0])
			case newProcess:
				main.turn(tc.prompts[0], tc.replies[0])
				probe = newPiFrames(false)
				probe.turn(tc.prompts[1], tc.replies[1])
			default:
				for i, prompt := range tc.prompts {
					main.turn(prompt, tc.replies[i])
				}
			}
			root := t.TempDir()
			fixture := syntheticPiFixture(t, root, tc.id, tc.profile, main, probe)
			plan := map[string]any{"provider": "pi", "caseId": "SDK-CASE-" + tc.id, "piAdmission": true, "prompts": tc.prompts, "driverProfile": tc.profile}
			if tc.id == "044" {
				plan["model"] = "fixture/group/free-worker"
			}
			if tc.id == "065" {
				plan["model"] = "fixture065/group/free-worker"
				plan["args"] = []string{"--mode", "rpc", "--model", "fixture065/group/free-worker"}
			}
			if tc.id == "045" {
				plan["scenario"] = map[string]any{"parameters": map[string]any{"additionalSystemPrompt": map[string]any{
					"open": "Reply with only CEDAR_OPEN_045.", "resume": "Reply with only WILLOW_RESUME_045.",
				}}}
			}
			if mcp || approval {
				plan["args"] = []string{"-e", piTestExtension}
			}
			workspace := t.TempDir()
			if tc.id == "043" || newProcess {
				writePiTestHistory(t, root, plan, tc.prompts, tc.replies, workspace)
			}
			for _, name := range []string{"case.json", "plan.json"} {
				require.NoError(t, writeJSON(filepath.Join(root, name), plan))
			}
			request := filepath.Join(root, "request.json")
			require.NoError(t, writeJSON(request, map[string]any{
				"case": plan["caseId"], "materials": root, "output": root, "workspace": workspace, "policy": "preserve",
				"peer": map[string]any{"fixtureDir": fixture.FixtureDir, "connection": "main"},
			}))
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			output, err := exec.CommandContext(ctx, driverBinary, "--request", request).CombinedOutput()
			require.NoError(t, err, "%s", output)
			var result struct{ Status, Message, ExecutionID string }
			require.NoError(t, readJSON(filepath.Join(root, "result.json"), &result))
			require.Equal(t, "passed", result.Status, "%s", result.Message)
			report, err := fixture.ExecutionReport(result.ExecutionID)
			require.NoError(t, err)
			require.Equal(t, replay.ExecutionStatusPassed, report.Status)
			require.Equal(t, fixture.Current.Connections, slices.Collect(func(yield func(string) bool) {
				for _, c := range report.Connections {
					require.True(t, c.FullConsumption && c.ClientEOF && c.CleanupComplete && !c.NativeLaunched)
					if !yield(c.ID) {
						return
					}
				}
			}))
			if tc.id == "031" {
				output, err := os.ReadFile(filepath.Join(root, "deliveries.jsonl"))
				require.NoError(t, err)
				require.Contains(t, string(output), `"type":"core.stopped"`)
			}
			if tc.id == "065" {
				var receipt modelFailureReceipt
				var events []agent.Event
				require.NoError(t, readRecords(filepath.Join(root, "deliveries.jsonl"), func(index int, raw json.RawMessage) error {
					if index == 1 {
						return json.Unmarshal(raw, &receipt)
					}
					var event agent.Event
					if err := json.Unmarshal(raw, &event); err != nil {
						return err
					}
					events = append(events, event)
					return nil
				}))
				require.True(t, receipt.applied())
				trace := nativeTrace{}
				decoder := json.NewDecoder(bytes.NewReader(main.Bytes()))
				for decoder.More() {
					var frame nativeRecord
					require.NoError(t, decoder.Decode(&frame))
					frame.Ordinal = len(trace) + 1
					trace = append(trace, frame)
				}
				_, _, end := piModelFailure(trace, receipt).projected("pi", receipt.SessionID, events)
				require.NotEmpty(t, end)
			}
		})
	}
}

func syntheticPiFixture(t *testing.T, root, id, profile string, main, probe *piFrames) *replay.Fixture {
	t.Helper()
	source, err := mocktest.Capture(root, "pi", main.Bytes(), mocktest.Options{})
	require.NoError(t, err)
	plan := map[string]any{"provider": "pi", "caseId": "SDK-CASE-" + id, "driverProfile": profile, "provenance": "synthetic"}
	if id == "044" {
		plan["model"] = "fixture/group/free-worker"
	}
	planPath := filepath.Join(source, "plan.json")
	require.NoError(t, writeJSON(planPath, plan))
	var manifest map[string]any
	manifestPath := filepath.Join(source, "manifest.json")
	require.NoError(t, readJSON(manifestPath, &manifest))
	planBytes, err := os.ReadFile(planPath)
	require.NoError(t, err)
	manifest["planSHA256"] = digest(planBytes)
	if probe != nil {
		probeSource, err := mocktest.Capture(root, "pi", probe.Bytes(), mocktest.Options{})
		require.NoError(t, err)
		const phase = "remote-probe/raw/raw.jsonl"
		path := filepath.Join(source, phase)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		frames, err := os.ReadFile(filepath.Join(probeSource, "raw", "raw.jsonl"))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, frames, 0o600))
		manifest["remotePhaseFiles"] = map[string]any{phase: digest(frames)}
	}
	require.NoError(t, writeJSON(manifestPath, manifest))
	fixture, err := replay.Prepare(replay.PrepareOptions{Agent: "pi", FixtureDir: filepath.Join(root, "fixture"), Recording: source})
	require.NoError(t, err)
	return fixture
}

func writePiTestHistory(t *testing.T, root string, plan map[string]any, prompts, replies []string, cwd string) {
	t.Helper()
	target := "config/sessions/admission/synthetic_" + piTestID + ".jsonl"
	source := "history/runtime/" + target
	path := filepath.Join(root, source)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	var content bytes.Buffer
	out := json.NewEncoder(&content)
	require.NoError(t, out.Encode(map[string]any{"type": "session", "id": piTestID, "cwd": cwd}))
	for index, prompt := range prompts {
		require.NoError(t, out.Encode(map[string]any{"type": "message", "message": map[string]any{"role": "user", "content": prompt}}))
		require.NoError(t, out.Encode(map[string]any{"type": "message", "message": map[string]any{"role": "assistant", "content": piTextBlocks(replies[index])}}))
	}
	require.NoError(t, os.WriteFile(path, content.Bytes(), 0o600))
	plan["historyBindings"] = []map[string]any{{
		"role": "runtime", "sessionId": piTestID, "source": source, "nativeTarget": target,
		"sha256": digest(content.Bytes()), "project": cwd,
	}}
}

type piFrames struct {
	bytes.Buffer
	serial int
	mcp    bool
}

func newPiFrames(extension bool) *piFrames {
	w := &piFrames{}
	w.command("get_state", nil, map[string]any{"sessionId": piTestID})
	if extension {
		w.command("get_commands", nil, map[string]any{"commands": []map[string]any{{
			"name": "agent-sdk-session-ready", "source": "extension", "sourceInfo": map[string]any{"path": piTestExtension},
		}}})
	}
	return w
}

func (w *piFrames) frame(direction string, wire map[string]any) {
	if err := json.NewEncoder(&w.Buffer).Encode(map[string]any{"direction": direction, "channel": "protocol", "epoch": 1, "wire": wire}); err != nil {
		panic(err)
	}
}

func (w *piFrames) event(wire map[string]any) { w.frame("s2c", wire) }

func (w *piFrames) command(command string, args, data map[string]any) {
	w.serial++
	id := strconv.Itoa(w.serial)
	if args == nil {
		args = map[string]any{}
	}
	args["id"], args["type"] = id, command
	w.frame("c2s", args)
	resp := map[string]any{"type": "response", "id": id, "command": command, "success": data != nil}
	if data != nil {
		resp["data"] = data
	} else {
		resp["error"] = "controlled rejection"
	}
	w.event(resp)
}

func (w *piFrames) prompt(message, disposition string) {
	var data map[string]any
	if disposition != "" {
		data = map[string]any{"disposition": disposition}
	}
	w.command("prompt", map[string]any{"message": message, "streamingBehavior": "steer"}, data)
	if disposition == "started" {
		w.event(map[string]any{"type": "agent_start"})
	}
}

func piTextBlocks(s string) []map[string]any { return []map[string]any{{"type": "text", "text": s}} }

func (w *piFrames) toolStart(id, name string, args map[string]any) {
	w.event(map[string]any{"type": "tool_execution_start", "toolName": name, "toolCallId": id, "args": args})
}

func (w *piFrames) toolEnd(id, name, text string, denied bool) {
	result := map[string]any{"content": piTextBlocks(text)}
	event := map[string]any{"type": "tool_execution_end", "toolName": name, "toolCallId": id, "isError": denied, "result": result}
	if !denied {
		event["durationMs"] = 5
		if name == "bash" {
			result["structuredContent"] = map[string]any{"output": text, "exit_code": 0}
		}
	}
	w.event(event)
}

func (w *piFrames) approval(code string) {
	toolName, detail, result := "write", "sdk-test-marker.txt", "Successfully wrote to sdk-test-marker.txt"
	args := map[string]any{"path": detail, "content": "approved controlled marker\n"}
	if code == "008" {
		args["content"] = "reject this controlled marker\n"
	}
	if code == "010" || code == "011" {
		toolName, detail, result = "bash", "printf 'approved controlled command'", "approved controlled command"
		if code == "011" {
			detail = "printf 'rejected controlled command'"
		}
		args = map[string]any{"command": detail}
	}
	denied := code == "008" || code == "011"
	if denied {
		result = "Agent SDK tool approval denied"
	}
	w.toolStart("approval-call", toolName, args)
	message, err := json.Marshal(map[string]any{"tool": toolName, "toolCallId": "approval-call", "detail": detail})
	if err != nil {
		panic(err)
	}
	w.event(map[string]any{
		"type": "extension_ui_request", "id": "approval-dialog", "method": "confirm",
		"title": "Agent SDK tool approval", "message": string(message), "timeout": 30000,
	})
	w.frame("c2s", map[string]any{"type": "extension_ui_response", "id": "approval-dialog", "confirmed": !denied})
	w.toolEnd("approval-call", toolName, result, denied)
}

func (w *piFrames) turn(prompt, reply string) {
	w.prompt(prompt, "started")
	if w.mcp {
		w.toolStart("test-call", piTestMCPTool, map[string]any{})
		w.toolEnd("test-call", piTestMCPTool, piTestToken, false)
	}
	w.finish(reply)
}

func (w *piFrames) finish(reply string) {
	w.event(map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "stopReason": "stop", "content": piTextBlocks(reply)}})
	w.event(map[string]any{"type": "agent_settled", "aborted": false})
}
