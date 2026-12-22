package codexsim

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/codex"
	recording "github.com/zoumo/agent-sdk-go/internal/testsupport/codex/replay"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/mocktest"
)

func TestCodexAdmissionRunsAgainstStrictSyntheticPeer(t *testing.T) {
	token := "REPLAY_MCP_" + strings.Repeat("a", 64)
	for _, tc := range []struct {
		id, reply, next, transport string
		recordedRead               bool
		resumeEffort               string
	}{
		{id: "031", reply: "Ready"},
		{id: "043", reply: "quartz", next: "indigo"},
		{id: "044", reply: "Ready", next: "marble-river-617"},
		{id: "044", reply: "Ready", next: "marble-river-617", recordedRead: true},
		{id: "044", reply: "Ready", next: "marble-river-617", recordedRead: true, resumeEffort: "medium"},
		{id: "045", reply: "CEDAR_OPEN_045", next: "WILLOW_RESUME_045"},
		{id: "046", reply: token, transport: "stdio"},
		{id: "047", reply: token, transport: "http"},
		{id: "065"},
	} {
		name := tc.id
		if tc.recordedRead {
			name += "-recorded-read"
		}
		if tc.resumeEffort != "" {
			name += "-" + tc.resumeEffort
		}
		t.Run(name, func(t *testing.T) {
			frames := admissionFrames{t: t, frames: rootPrefix(t)[:3], id: 102}
			plan := admissionPlan{CaseID: "SDK-CASE-" + tc.id, Prompts: []string{"first synthetic prompt"}}
			if tc.next != "" {
				plan.Prompts = append(plan.Prompts, "second synthetic prompt")
			}
			params := map[string]any{}
			resumeParams := map[string]any{}
			if tc.resumeEffort != "" {
				resumeParams["config"] = map[string]any{"model_reasoning_effort": tc.resumeEffort}
			}
			if tc.id == "045" {
				instructions := &plan.Scenario.Parameters.AdditionalSystemPrompt
				instructions.Open = "Reply only CEDAR_OPEN_045"
				instructions.Resume = "Reply only WILLOW_RESUME_045"
				params["developerInstructions"] = instructions.Open
				resumeParams["developerInstructions"] = instructions.Resume
			}
			if tc.transport != "" {
				plan.Scenario.Parameters.MCPTransport = tc.transport
				plan.Scenario.Parameters.MCPTool = admissionMCPTool
				server := map[string]any{"url": "http://127.0.0.1:9317/mcp"}
				if tc.transport == "stdio" {
					server = map[string]any{"command": "python3", "args": []string{"-u", "-c", "unused synthetic fixture", "stdio", token, "/tmp/test-receipt"}}
				}
				params["config"] = map[string]any{"mcp_servers." + admissionMCPServer: server}
			}

			if tc.id == "065" {
				plan.Model = "group/free-worker"
				plan.Prompts[0] = "Reply only TEST065."
				params["model"] = plan.Model
			}
			frames.attach("thread/start", params)
			var history []any
			if tc.id == "065" {
				frames.failure(plan.Prompts[0])
			} else {
				history = frames.turn("turn-1", plan.Prompts[0], tc.reply, tc.transport != "")
			}
			switch tc.id {
			case "043":
				history = append(history, frames.turn("turn-2", plan.Prompts[1], tc.next, false)...)
				frames.detach()
				frames.read()
				frames.rpc("thread/items/list", map[string]any{"threadId": "root", "sortDirection": "asc"}, map[string]any{"data": history})
			case "044", "045":
				frames.detach()
				if tc.recordedRead {
					frames.read()
				}
				frames.attach("thread/resume", resumeParams)
				frames.turn("turn-2", plan.Prompts[1], tc.next, false)
				frames.detach()
			case "031":
				frames.detach()
				frames.read()
			default:
				frames.detach()
			}

			mock, root, raw := makeAdmissionFixture(t, frames.frames)
			data, err := json.Marshal(plan)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(root, "plan.json"), data, 0o600))
			var business bytes.Buffer
			require.NoError(t, AcceptAdmission(t.Context(), mock, root, raw, &business))
			if tc.id == "044" || tc.id == "045" {
				require.Equal(t, !tc.recordedRead, strings.Contains(business.String(), `"provenance":"synthetic"`))
			}
			if tc.id == "031" {
				require.Contains(t, business.String(), `"coreResourcesReleasedOnce":true`)
			}
			if tc.id == "065" {
				require.Contains(t, business.String(), `"Submission":"turn-1"`)
				require.Contains(t, business.String(), `"reason":"native_error"`)
				require.Contains(t, business.String(), `"stopReason":"failed"`)
			}
		})
	}
}

func TestCodexAdmissionSendAcceptsNativeRejection(t *testing.T) {
	frames := rootPrefix(t)
	addRoot(&frames, "c2s", `{"id":103,"method":"turn/start","params":{"threadId":"thread-001","input":[{"type":"text","text":"first"}]}}`)
	addRoot(&frames, "s2c", `{"id":103,"result":{"turn":{"id":"turn-1","items":[],"status":"inProgress"}}}`)
	addRoot(&frames, "s2c", `{"method":"turn/started","params":{"threadId":"thread-001","turn":{"id":"turn-1","items":[],"status":"inProgress"}}}`)
	addRoot(&frames, "s2c", `{"method":"item/started","params":{"threadId":"thread-001","turnId":"turn-1","startedAtMs":1,"item":{"type":"agentMessage","id":"progress","text":""}}}`)
	addRoot(&frames, "c2s", `{"id":104,"method":"turn/start","params":{"threadId":"thread-001","input":[{"type":"text","text":"second"}]}}`)
	addRoot(&frames, "s2c", `{"id":104,"error":{"code":-32602,"message":"synthetic rejection"}}`)
	addRoot(&frames, "s2c", `{"method":"turn/completed","params":{"threadId":"thread-001","turn":{"id":"turn-1","items":[],"status":"completed"}}}`)
	mock, _, raw := makeAdmissionFixture(t, frames)
	require.NoError(t, AcceptSendOnly(t.Context(), mock, raw, codex.ChildDetailPreserve, io.Discard, []string{"first", "second"}))
}

func makeAdmissionFixture(t *testing.T, frames []recording.Frame) (*mocktest.Session, string, string) {
	t.Helper()
	var capture bytes.Buffer
	for i, frame := range frames {
		row := map[string]any{"ordinal": i + 1, "direction": frame.Direction, "channel": "protocol", "epoch": 1, "elapsedMs": 0, "wire": frame.Wire}
		require.NoError(t, json.NewEncoder(&capture).Encode(row))
	}
	root := t.TempDir()
	raw := filepath.Join(root, "raw.jsonl")
	require.NoError(t, os.WriteFile(raw, capture.Bytes(), 0o600))
	mock, err := mocktest.Prepare(t.TempDir(), "codex", capture.Bytes(), mocktest.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { verifySDKSession(t, mock, "passed") })
	return mock, root, raw
}

type admissionFrames struct {
	t      *testing.T
	frames []recording.Frame
	id     int
}

func (f *admissionFrames) add(direction string, wire any) {
	raw, err := json.Marshal(wire)
	require.NoError(f.t, err)
	addRoot(&f.frames, direction, string(raw))
}

func (f *admissionFrames) rpc(method string, params, result any) {
	f.add("c2s", map[string]any{"id": f.id, "method": method, "params": params})
	f.add("s2c", map[string]any{"id": f.id, "result": result})
	f.id++
}

func (f *admissionFrames) attach(method string, params map[string]any) {
	f.rpc("config/read", map[string]any{"cwd": "/fixture/project"}, map[string]any{"config": map[string]any{"features": map[string]any{"multi_agent_v2": false}}})
	params["cwd"] = "/fixture/project"
	params["approvalPolicy"] = "never"
	params["sandbox"] = "danger-full-access"
	result := map[string]any{
		"thread": admissionThread(), "approvalPolicy": "never",
		"approvalsReviewer": "user", "cwd": "/fixture/project", "model": "synthetic",
		"modelProvider": "synthetic", "sandbox": map[string]any{"type": "dangerFullAccess"},
	}
	if method != "thread/resume" {
		f.rpc(method, params, result)
		return
	}
	params["threadId"] = "root"
	params["excludeTurns"] = true
	f.add("c2s", map[string]any{"id": f.id, "method": method, "params": params})
	f.add("s2c", map[string]any{
		"method": "thread/status/changed",
		"params": map[string]any{"threadId": "root", "status": map[string]any{"type": "notLoaded"}},
	})
	f.add("s2c", map[string]any{"id": f.id, "result": result})
	f.id++
	usage := map[string]any{
		"totalTokens": 8, "inputTokens": 6, "cachedInputTokens": 0,
		"outputTokens": 2, "reasoningOutputTokens": 0,
	}
	f.add("s2c", map[string]any{
		"method": "thread/tokenUsage/updated",
		"params": map[string]any{
			"threadId": "root", "turnId": "turn-1",
			"tokenUsage": map[string]any{"total": usage, "last": usage},
		},
	})
	if instruction, ok := params["developerInstructions"].(string); ok {
		item := map[string]any{
			"type": "message", "role": "developer",
			"content": []any{map[string]any{"type": "input_text", "text": instruction}},
		}
		f.rpc("thread/inject_items", map[string]any{"threadId": "root", "items": []any{item}}, map[string]any{})
	}
}

func (f *admissionFrames) read() {
	f.rpc("thread/read", map[string]any{"threadId": "root", "includeTurns": false}, map[string]any{"thread": admissionThread()})
}

func (f *admissionFrames) detach() {
	f.rpc("thread/unsubscribe", map[string]any{"threadId": "root"}, map[string]any{"status": "unsubscribed"})
}

func admissionThread() map[string]any {
	return map[string]any{
		"id": "root", "sessionId": "root", "cliVersion": "synthetic", "createdAt": 1, "updatedAt": 1,
		"cwd": "/fixture/project", "ephemeral": false, "modelProvider": "synthetic", "preview": "", "source": "appServer",
		"status": map[string]any{"type": "idle"}, "turns": []any{}, "projectId": nil,
	}
}

func (f *admissionFrames) turn(id, prompt, reply string, useMCP bool) []any {
	input := []any{map[string]any{"type": "text", "text": prompt}}
	turn := map[string]any{"id": id, "items": []any{}, "status": "inProgress"}
	f.rpc("turn/start", map[string]any{"threadId": "root", "input": input}, map[string]any{"turn": turn})
	emit := func(method, key string, value any) {
		params := map[string]any{"threadId": "root", "turnId": id, key: value}
		switch method {
		case "item/started":
			params["startedAtMs"] = 1
		case "item/completed":
			params["completedAtMs"] = 2
			params["startedAtMs"] = 1
		}
		f.add("s2c", map[string]any{"method": method, "params": params})
	}
	emit("turn/started", "turn", turn)
	user := map[string]any{"type": "userMessage", "id": id + "-user", "content": input}
	assistant := map[string]any{"type": "agentMessage", "id": id + "-assistant", "text": reply}
	emit("item/completed", "item", user)
	if useMCP {
		tool := map[string]any{
			"type": "mcpToolCall", "id": id + "-tool", "server": admissionMCPServer,
			"tool": admissionMCPTool, "arguments": map[string]any{}, "status": "inProgress",
		}
		emit("item/started", "item", tool)
		tool["status"] = "completed"
		tool["result"] = map[string]any{"content": []any{map[string]any{"type": "text", "text": reply}}}
		emit("item/completed", "item", tool)
	}
	emit("item/completed", "item", assistant)
	turn["status"] = "completed"
	emit("turn/completed", "turn", turn)
	return []any{map[string]any{"turnId": id, "item": user}, map[string]any{"turnId": id, "item": assistant}}
}

func (f *admissionFrames) failure(prompt string) {
	input := []any{map[string]any{"type": "text", "text": prompt}}
	turn := map[string]any{"id": "turn-1", "items": []any{}, "status": "inProgress"}
	f.rpc("turn/start", map[string]any{"threadId": "root", "input": input}, map[string]any{"turn": turn})
	emit := func(method string, params map[string]any) {
		params["threadId"] = "root"
		f.add("s2c", map[string]any{"method": method, "params": params})
	}
	emit("turn/started", map[string]any{"turn": turn})
	emit("item/completed", map[string]any{
		"turnId": "turn-1", "completedAtMs": 2, "startedAtMs": 1,
		"item": map[string]any{"type": "userMessage", "id": "user-1", "content": input},
	})
	emit("thread/status/changed", map[string]any{"status": map[string]any{"type": "systemError"}})
	modelError := map[string]any{"message": "fixture065_model_rejected"}
	emit("error", map[string]any{"turnId": "turn-1", "willRetry": false, "error": modelError})
	turn["status"], turn["error"] = "failed", modelError
	emit("turn/completed", map[string]any{"turn": turn})
}
