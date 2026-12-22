package simulate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/mocktest"
	"github.com/zoumo/agent-sdk-go/replay"
)

type acpObject = map[string]any

const (
	admissionSession = "controlled-antigravity-session"
	admissionCwd     = "/replay/workspace"
	admissionModel   = "gemini-4-neon"
)

func TestAntigravityAdmissionStrictReplayWithSyntheticPeers(t *testing.T) {
	for _, key := range []string{"history.read-main-messages", "session.resume-with-context", "config.append-system-instruction-at-open", "tools.call-external-mcp[stdio]", "tools.call-external-mcp[streamable-http]"} {
		id := builtinSelection(t, "antigravity", key).Behavior.Binding.MaterialID
		t.Run(id, func(t *testing.T) {
			dir := t.TempDir()
			// This synthetic capture exercises the frozen driver plan.
			fixture, err := replay.Prepare(replay.PrepareOptions{
				FixtureDir: filepath.Join(dir, "source"), Agent: "antigravity", Case: key, Model: admissionModel,
			})
			require.NoError(t, err)
			var plan acpObject
			require.NoError(t, readJSON(filepath.Join(fixture.FixtureDir, "source", "plan.json"), &plan))
			plan["project"], plan["provenance"] = admissionCwd, "synthetic"
			inputs := plan["prompts"].([]any)
			output := filepath.Join(dir, "output")
			main := new(admissionACP)
			var probe *admissionACP
			switch id {
			case "SDK-CASE-043":
				main.open(false, "", nil)
				main.prompt(inputs[0], "quartz", nil)
				main.prompt(inputs[1], "indigo", nil)
				probe = new(admissionACP)
				probe.initialize(false)
				id := probe.request("session/load", acpObject{"cwd": admissionCwd, "sessionId": admissionSession, "mcpServers": []any{}})
				probe.update("user_message_chunk", acpObject{"content": acpObject{"type": "text", "text": inputs[0]}})
				probe.update("agent_message_chunk", acpObject{"content": acpObject{"type": "text", "text": "qua"}})
				probe.update("agent_message_chunk", acpObject{"content": acpObject{"type": "text", "text": "rtz"}})
				probe.update("user_message_chunk", acpObject{"content": acpObject{"type": "text", "text": inputs[1]}})
				probe.update("agent_message_chunk", acpObject{"content": acpObject{"type": "text", "text": "indigo"}})
				probe.reply(id, acpObject{})
				// ACP can send usage after the load response has completed the history read.
				probe.update("usage_update", acpObject{"used": 1, "size": 1024})
				probe.frames[len(probe.frames)-1]["delayMs"] = 100
			case "SDK-CASE-044":
				main.open(false, "", nil)
				main.prompt(inputs[0], "Ready.", nil)
				probe = new(admissionACP)
				probe.open(true, "", nil)
				probe.prompt(inputs[1], "marble-river-617", nil)
			case "SDK-CASE-045":
				main.open(false, "Reply with only CEDAR_OPEN_045.", nil)
				main.prompt(inputs[0], "CEDAR_OPEN_045", nil)
				probe = new(admissionACP)
				probe.open(true, "Reply with only WILLOW_RESUME_045.", nil)
				probe.prompt(inputs[1], "WILLOW_RESUME_045", nil)
			case "SDK-CASE-046", "SDK-CASE-047":
				transport := "stdio"
				server := acpObject{"name": "fixture", "command": "node", "args": []string{
					admissionCwd + "/.replay-mcp-fixture.mjs", admissionCwd + "/.replay-mcp-audit.json", "replay-token",
				}, "env": []any{}}
				if id == "SDK-CASE-047" {
					transport = "http"
					server = acpObject{"name": "fixture", "type": "http", "url": "http://127.0.0.1:43210/mcp", "headers": []any{}}
				}
				main.open(false, "", server)
				const marker = "REPLAY_0123456789abcdef0123456789abcdef"
				receiptBytes, err := json.Marshal(acpObject{"request": acpObject{
					"jsonrpc": "2.0", "id": 7, "method": "tools/call", "params": acpObject{"name": "replay_token", "arguments": acpObject{}},
				}, "marker": marker, "transport": transport, "evidence": acpObject{
					"protocolVersion": "2026-07-28", "transport": transport, "firstMethod": "server/discover",
					"firstProtocolVersion": "2026-07-28", "callProtocolVersion": "2026-07-28", "marker": marker,
				}})
				require.NoError(t, err)
				receipt := string(receiptBytes)
				main.prompt(inputs[0], "Token: "+marker, func() {
					main.update("tool_call", acpObject{
						"toolCallId": "fixture-call", "name": "mcp_fixture_replay_token", "kind": "other", "status": "in_progress", "rawInput": acpObject{},
					})
					main.update("tool_call_update", acpObject{
						"toolCallId": "fixture-call", "status": "completed", "rawOutput": receipt,
						"content": []acpObject{{"type": "content", "content": acpObject{"type": "text", "text": receipt}}},
					})
				})
			}
			source := writeAdmissionCapture(t, dir, plan, main, probe)
			require.NoError(t, execute(t.Context(), options{
				Recording: source, Driver: driverBinary, Output: output, Jobs: 1, Timeout: 10 * time.Second,
			}))
			var evidence struct {
				Status     string
				Executions []struct {
					Connections []struct {
						ID              string
						FullConsumption bool
						ClientEOF       bool
						CleanupComplete bool
						NativeLaunched  bool
					}
				}
			}
			require.NoError(t, readJSON(filepath.Join(output, "preserve", "evidence.json"), &evidence))
			require.Equal(t, "passed", evidence.Status)
			require.Len(t, evidence.Executions, 1)
			want := []string{"main"}
			if probe != nil {
				want = append(want, "probe")
			}
			var got []string
			for _, connection := range evidence.Executions[0].Connections {
				got = append(got, connection.ID)
				require.True(t, connection.FullConsumption)
				require.True(t, connection.ClientEOF)
				require.True(t, connection.CleanupComplete)
				require.False(t, connection.NativeLaunched)
			}
			require.ElementsMatch(t, want, got)
		})
	}
}

type admissionACP struct {
	nextID int
	frames []acpObject
}

func (a *admissionACP) frame(direction string, wire acpObject) {
	wire["jsonrpc"] = "2.0"
	a.frames = append(a.frames, acpObject{"direction": direction, "channel": "protocol", "epoch": 1, "elapsedMs": 0, "wire": wire})
}

func (a *admissionACP) request(method string, params acpObject) int {
	a.nextID++
	a.frame("c2s", acpObject{"id": a.nextID, "method": method, "params": params})
	return a.nextID
}

func (a *admissionACP) reply(id int, result acpObject) {
	a.frame("s2c", acpObject{"id": id, "result": result})
}

func (a *admissionACP) initialize(interactive bool) {
	params := acpObject{"protocolVersion": 1}
	if interactive {
		params["clientCapabilities"] = acpObject{"elicitation": acpObject{"form": acpObject{}}}
	}
	a.reply(a.request("initialize", params), acpObject{
		"protocolVersion": 1, "authMethods": []acpObject{{"id": "gemini-api-key"}}, "agentCapabilities": acpObject{"loadSession": true},
	})
	a.reply(a.request("authenticate", acpObject{"methodId": "gemini-api-key"}), acpObject{})
}

func (a *admissionACP) open(resume bool, instruction string, server acpObject) {
	a.initialize(true)
	method := "session/new"
	params := acpObject{"cwd": admissionCwd, "mcpServers": []acpObject{}}
	if resume {
		method, params["sessionId"] = "session/resume", admissionSession
	}
	if instruction != "" {
		params["_meta"] = acpObject{"antigravity": acpObject{"systemPrompt": acpObject{"append": instruction}}}
	}
	if server != nil {
		params["mcpServers"] = []acpObject{server}
	}
	a.reply(a.request(method, params), acpObject{"sessionId": admissionSession})
	a.reply(a.request("session/set_mode", acpObject{"sessionId": admissionSession, "modeId": "default"}), acpObject{})
	a.reply(a.request("session/set_config_option", acpObject{
		"sessionId": admissionSession, "configId": "model", "value": admissionModel,
	}), acpObject{"configOptions": []acpObject{{"id": "model", "name": "Model", "type": "select", "currentValue": admissionModel}}})
}

func (a *admissionACP) update(kind string, update acpObject) {
	update["sessionUpdate"] = kind
	a.frame("s2c", acpObject{"method": "session/update", "params": acpObject{"sessionId": admissionSession, "update": update}})
}

func (a *admissionACP) prompt(input any, answer string, tool func()) {
	id := a.request("session/prompt", acpObject{
		"sessionId": admissionSession, "prompt": []acpObject{{"type": "text", "text": input}},
	})
	if tool != nil {
		tool()
	}
	a.update("agent_message_chunk", acpObject{"content": acpObject{"type": "text", "text": answer}})
	a.reply(id, acpObject{"stopReason": "end_turn"})
}

func writeAdmissionCapture(t *testing.T, dir string, plan acpObject, main, probe *admissionACP) string {
	t.Helper()
	capture := func(a *admissionACP) string {
		raw, err := json.Marshal(acpObject{"version": 1, "frames": a.frames})
		require.NoError(t, err)
		source, err := mocktest.Capture(dir, "antigravity", raw, mocktest.Options{})
		require.NoError(t, err)
		return source
	}
	root := capture(main)
	writeJSONTest(t, filepath.Join(root, "plan.json"), plan)
	refreshSyntheticBinding(t, root)
	if probe != nil {
		const path = "remote-probe/raw/raw.jsonl"
		probeRoot := capture(probe)
		raw, err := os.ReadFile(filepath.Join(probeRoot, "raw", "raw.jsonl"))
		require.NoError(t, err)
		dst := filepath.Join(root, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(dst), 0o700))
		require.NoError(t, os.WriteFile(dst, raw, 0o600))
		var manifest acpObject
		require.NoError(t, readJSON(filepath.Join(root, "manifest.json"), &manifest))
		manifest["remotePhaseFiles"] = acpObject{path: digest(raw)}
		writeJSONTest(t, filepath.Join(root, "manifest.json"), manifest)
	}
	return root
}
