package claudesim

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/client/claude/types"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/mocktest"
)

func TestAdmissionMainHistoryUsesOrderedNativeRows(t *testing.T) {
	const id = "a5771914-2782-4b7d-b434-5891a29c1d63"
	// Claude's public local-history query rejects truncated project keys.
	// Set TMPDIR before the first TempDir call allocates the shared test directory.
	t.Setenv("TMPDIR", "/tmp")
	root := t.TempDir()
	prompts := []string{"Reply with quartz.", "Reply with indigo."}
	replies := []string{"quartz", "indigo"}
	rows := []string{
		`>{"type":"control_request","request_id":"init","request":{"subtype":"initialize","hooks":null}}`,
		initializedFrame,
	}
	for i, prompt := range prompts {
		rows = append(rows, fmt.Sprintf(`>{"type":"user","session_id":"default","parent_tool_use_id":null,"message":{"role":"user","content":%q}}`, prompt))
		if i == 0 {
			rows = append(rows, fmt.Sprintf(`<{"type":"system","subtype":"init","session_id":%q,"claude_code_version":"2.1.293"}`, id))
		}
		rows = append(rows, fmt.Sprintf(`<{"type":"result","session_id":%q,"subtype":"success","is_error":false,"result":%q}`, id, replies[i]))
	}
	capture := recordedCapture(t, rows)
	raw := filepath.Join(root, "raw")
	require.NoError(t, os.Mkdir(raw, 0o700))
	writeAdmissionCapture(t, raw, capture, []string{"--verbose"})
	session, err := mocktest.Prepare(t.TempDir(), "claude", []byte(capture), mocktest.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { verifyMockSession(t, session, "passed") })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, err := runAdmissionPhase(ctx, session, admissionPhase{
		connection: "main", captureDir: raw, prompts: prompts, wantResults: replies,
	}, json.NewEncoder(io.Discard))
	require.NoError(t, err)
	require.Equal(t, id, result.sessionID)
	workspace, err := filepath.EvalSymlinks(result.host.Workspace)
	require.NoError(t, err)

	// Author the saved view a native recording would supply. This test is
	// synthetic and deliberately separate from recorder provenance checks.
	roles := []string{"user", "assistant", "user", "assistant"}
	texts := []string{prompts[0], replies[0], prompts[1], replies[1]}
	var transcript []byte
	var parent any
	for i, role := range roles {
		uuid := strconv.Itoa(i)
		row, err := json.Marshal(map[string]any{
			"type": role, "uuid": uuid, "parentUuid": parent, "sessionId": id, "cwd": workspace,
			"message": map[string]string{"role": role, "content": texts[i]},
		})
		require.NoError(t, err)
		transcript = append(append(transcript, row...), '\n')
		parent = uuid
	}
	project := regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(workspace, "-")
	local := filepath.Join(result.host.Config, "projects", project, id+".jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(local), 0o700))
	require.NoError(t, os.WriteFile(local, transcript, 0o600))
	frozen := "frozen-main.jsonl"
	require.NoError(t, os.WriteFile(filepath.Join(root, frozen), transcript, 0o600))
	writeAdmissionJSON(t, filepath.Join(root, "plan.json"), map[string]any{
		"historyBindings": []map[string]string{{
			"role": "runtime", "source": frozen, "sessionId": id, "sha256": fmt.Sprintf("%x", sha256.Sum256(transcript)),
		}},
	})
	require.NoError(t, checkAdmissionHistory(ctx, root, result, prompts, json.NewEncoder(io.Discard)))
	result.replies[0], result.replies[1] = result.replies[1], result.replies[0]
	require.ErrorContains(t, checkAdmissionHistory(ctx, root, result, prompts, json.NewEncoder(io.Discard)), "differs from the ordered live turns")
}

func TestAdmissionResumeAndAppendUseNativeClient(t *testing.T) {
	const (
		id          = "a5771914-2782-4b7d-b434-5891a29c1d63"
		prompt      = "Give the required reply. Use no tools."
		instruction = "Reply with only WILLOW_RESUME_045."
	)
	phase := admissionPhase{
		connection:  "main",
		captureDir:  t.TempDir(),
		prompts:     []string{prompt},
		wantResults: []string{"WILLOW_RESUME_045"},
		options: claude.SessionOptions{
			ResumeID:           id,
			AppendSystemPrompt: instruction,
		},
	}
	capture := recordedCapture(t, []string{
		`>{"type":"control_request","request_id":"init","request":{"subtype":"initialize","appendSystemPrompt":"Reply with only WILLOW_RESUME_045.","systemPromptSnapshot":false}}`,
		initializedFrame,
		`>{"type":"user","session_id":"default","parent_tool_use_id":null,"message":{"role":"user","content":"Give the required reply. Use no tools."}}`,
		fmt.Sprintf(`<{"type":"system","subtype":"init","session_id":%q,"claude_code_version":"2.1.293"}`, id),
		fmt.Sprintf(`<{"type":"result","session_id":%q,"subtype":"success","is_error":false,"result":"WILLOW_RESUME_045"}`, id),
	})
	writeAdmissionCapture(t, phase.captureDir, capture, []string{"--resume=" + id})
	session, err := mocktest.Prepare(t.TempDir(), "claude", []byte(capture), mocktest.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { verifyMockSession(t, session, "passed") })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, err := runAdmissionPhase(ctx, session, phase, json.NewEncoder(io.Discard))
	require.NoError(t, err)
	require.Equal(t, id, got.sessionID)
	require.Equal(t, []string{"WILLOW_RESUME_045"}, got.replies)

	phase.options.AppendSystemPrompt = "Reply with only WRONG_PHASE."
	initialize, _, err := admissionInputs(phase.captureDir, phase.prompts)
	require.NoError(t, err)
	phase.options.Initialize = &initialize
	require.ErrorContains(t, checkAdmissionArgs(phase), "differs from the selected phase instruction")
}

func TestAdmissionExternalMCPObservesToolResult(t *testing.T) {
	const (
		id     = "a5771914-2782-4b7d-b434-5891a29c1d63"
		prompt = "Call the external MCP tool replay_token exactly once."
		marker = "REPLAY_MCP_aaaa0000aaaa0000aaaa0000aaaa0000"
	)
	for _, tc := range []struct {
		profile, transport, config string
	}{
		{"mcp-stdio", "stdio", `{"mcpServers":{"fixture":{"type":"stdio","command":"/fixture/bin","args":["a","b"]}}}`},
		{"mcp-streamable-http", "http", `{"mcpServers":{"fixture":{"type":"http","url":"http://127.0.0.1:12345/mcp"}}}`},
	} {
		t.Run(tc.transport, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "raw")
			require.NoError(t, os.Mkdir(dir, 0o700))
			var config struct {
				Servers map[string]json.RawMessage `json:"mcpServers"`
			}
			require.NoError(t, json.Unmarshal([]byte(tc.config), &config))
			writeAdmissionJSON(t, filepath.Join(root, "claude-mcp.json"), map[string]any{
				"transport": tc.transport, "tool": "replay_token", "marker": marker, "server": config.Servers["fixture"],
				"evidence": map[string]any{
					"protocolVersion": "2026-07-28", "transport": tc.transport, "firstMethod": "server/discover",
					"firstProtocolVersion": "2026-07-28", "callProtocolVersion": "2026-07-28", "marker": marker,
				},
			})
			phase := admissionPhase{connection: "main", captureDir: dir, prompts: []string{prompt}}
			plan := admissionPlan{DriverProfile: tc.profile}
			plan.Scenario.Parameters.MCPTransport = tc.transport
			plan.Scenario.Parameters.MCPTool = "replay_token"
			capture := recordedCapture(t, []string{
				`>{"type":"control_request","request_id":"init","request":{"subtype":"initialize","hooks":null}}`,
				initializedFrame,
				fmt.Sprintf(`>{"type":"user","session_id":"default","parent_tool_use_id":null,"message":{"role":"user","content":%q}}`, prompt),
				fmt.Sprintf(`<{"type":"system","subtype":"init","session_id":%q,"claude_code_version":"2.1.293"}`, id),
				fmt.Sprintf(`<{"type":"assistant","session_id":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":"tool-1","name":"mcp__fixture__replay_token","input":{}}]}}`, id),
				fmt.Sprintf(`<{"type":"user","session_id":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool-1","content":[{"type":"text","text":%q}]}]}}`, id, marker),
				fmt.Sprintf(`<{"type":"result","session_id":%q,"subtype":"success","is_error":false,"result":%q}`, id, marker),
			})
			writeAdmissionCapture(t, dir, capture, []string{"--mcp-config=" + tc.config})
			phase, err := admissionMCPPhase(phase, plan)
			require.NoError(t, err)
			session, err := mocktest.Prepare(t.TempDir(), "claude", []byte(capture), mocktest.Options{})
			require.NoError(t, err)
			t.Cleanup(func() { verifyMockSession(t, session, "passed") })
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err = runAdmissionPhase(ctx, session, phase, json.NewEncoder(io.Discard))
			require.NoError(t, err)

			fake := &admissionTool{name: "mcp__fixture__replay_token", marker: marker}
			require.ErrorContains(t, fake.check(id, types.Content{}, marker), "external service result")
		})
	}
}

func writeAdmissionCapture(t *testing.T, dir, capture string, args []string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "raw.jsonl"), []byte(capture), 0o600))
	writeAdmissionJSON(t, filepath.Join(dir, "manifest.json"), map[string]any{
		"native": map[string]any{"args": args},
	})
}

func writeAdmissionJSON(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o600))
}
