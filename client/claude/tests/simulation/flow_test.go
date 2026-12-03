package claudesim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/mocktest"
)

func TestJoinInputCloseError(t *testing.T) {
	prior := errors.New("prior failure")
	closeFailure := errors.New("close failure")
	for _, tc := range []struct {
		name     string
		result   error
		inputErr error
		want     []error
	}{
		{name: "no error"},
		{name: "expected sentinel"},
		{name: "wrapped expected sentinel", inputErr: fmt.Errorf("watch: %w", claude.ErrInputClosed)},
		{name: "preserves prior result with sentinel", result: prior, inputErr: claude.ErrInputClosed, want: []error{prior}},
		{name: "joins unexpected failure", inputErr: closeFailure, want: []error{closeFailure}},
		{name: "joins with prior result", result: prior, inputErr: closeFailure, want: []error{prior, closeFailure}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := joinInputCloseError(tc.result, tc.inputErr)
			if len(tc.want) == 0 {
				require.NoError(t, got)
			}
			for _, want := range tc.want {
				require.ErrorIs(t, got, want)
			}
			require.NotErrorIs(t, got, claude.ErrInputClosed)
		})
	}
}

const initializedFrame = `<{"type":"control_response","response":{"subtype":"success","request_id":"init","response":{}}}`

func TestRecordedContinuationWithoutHistoryQueries(t *testing.T) {
	runRecordedContinuation(t, `{"subtype":"initialize","hooks":null}`, initializedFrame)
}

func TestRecordedActiveInputOnlyNeedsTheSecondWrite(t *testing.T) {
	const progress = `<{"type":"stream_event","session_id":"root","parent_tool_use_id":null,"event":{"type":"message_start","message":{"id":"response-1"}}}`
	const terminal = `<{"type":"result","session_id":"root","subtype":"success","is_error":false,"result":"done"}`
	for _, tc := range []struct {
		name, phase, failure, mockStatus string
		sendOnly                         bool
	}{
		{"current-sends-before-terminal", progress, "", "passed", true},
		{"current-without-progress", "", "lacks its complete case text or active progress", "failed", true},
		{"current-after-terminal", terminal, "ended before the supplementary write", "failed", true},
		{"frozen-requires-terminal", progress, "has no observed input/result", "passed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(root, "raw"), 0o700))
			parameters := map[string]string{}
			if tc.sendOnly {
				parameters["activeInputBoundary"] = "write"
			}
			writeAdmissionJSON(t, filepath.Join(root, "plan.json"), map[string]any{
				"project": root, "config": root, "driverProfile": "active-input",
				"scenario": map[string]any{"prompts": []string{"first", "second"}, "parameters": parameters},
			})
			rows := []string{
				`>{"type":"control_request","request_id":"init","request":{"subtype":"initialize","hooks":null}}`,
				initializedFrame,
				`>{"type":"user","session_id":"default","parent_tool_use_id":null,"message":{"role":"user","content":"first"}}`,
				`<{"type":"system","subtype":"init","session_id":"root","claude_code_version":"2.1.293"}`,
			}
			if tc.phase != "" {
				rows = append(rows, tc.phase)
			}
			rows = append(rows, `>{"type":"user","session_id":"default","parent_tool_use_id":null,"message":{"role":"user","content":"second"}}`)
			capture := recordedCapture(t, rows)
			require.NoError(t, os.WriteFile(filepath.Join(root, "raw", "raw.jsonl"), []byte(capture), 0o600))
			session, err := mocktest.Prepare(t.TempDir(), "claude", []byte(capture), mocktest.Options{})
			require.NoError(t, err)
			t.Cleanup(func() { verifyMockSession(t, session, tc.mockStatus) })
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			err = AcceptFlow(ctx, session, root, preparedHost(t, session), claude.ChildDetailPreserve, io.Discard)
			if tc.failure != "" {
				require.ErrorContains(t, err, tc.failure)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestRecordedEffortPreflightMatchesSetEffort(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, "raw"), 0o700))
	plan, err := json.Marshal(map[string]string{"Project": root, "Config": root, "DriverProfile": "structured-input"})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "plan.json"), plan, 0o600))
	rows := []string{
		`>{"type":"control_request","request_id":"init","request":{"subtype":"initialize","hooks":null}}`,
		`<{"type":"control_response","response":{"subtype":"success","request_id":"init","response":{}}}`,
		`>{"type":"user","session_id":"default","parent_tool_use_id":null,"message":{"role":"user","content":"first"}}`,
		`<{"type":"system","subtype":"init","session_id":"root","claude_code_version":"2.1.293"}`,
		`<{"type":"result","session_id":"root","subtype":"success","is_error":false,"result":"first"}`,
		`<{"type":"system","subtype":"session_state_changed","session_id":"root","state":"idle"}`,
		`>{"type":"control_request","request_id":"get","request":{"subtype":"get_settings"}}`,
		`<{"type":"control_response","response":{"subtype":"success","request_id":"get","response":{"applied":{"effort":"low","ultracode":false}}}}`,
		`>{"type":"control_request","request_id":"apply","request":{"subtype":"apply_flag_settings","settings":{"effortLevel":"high","ultracode":false}}}`,
		`<{"type":"control_response","response":{"subtype":"success","request_id":"apply"}}`,
		`>{"type":"user","session_id":"default","parent_tool_use_id":null,"message":{"role":"user","content":"second"}}`,
		`<{"type":"result","session_id":"root","subtype":"success","is_error":false,"result":"second"}`,
		`>{"type":"control_request","request_id":"query","request":{"subtype":"get_settings"}}`,
		`<{"type":"control_response","response":{"subtype":"success","request_id":"query","response":{"future":9007199254740993,"applied":{"effort":"high"}}}}`,
	}
	capture := recordedCapture(t, rows)
	require.NoError(t, os.WriteFile(filepath.Join(root, "raw", "raw.jsonl"), []byte(capture), 0o600))
	session, err := mocktest.Prepare(t.TempDir(), "claude", []byte(capture), mocktest.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { verifyMockSession(t, session, "passed") })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, AcceptFlow(ctx, session, root, preparedHost(t, session), claude.ChildDetailPreserve, io.Discard))
}

func runRecordedContinuation(t *testing.T, initialize string, startupFrames ...string) {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, "raw"), 0o700))
	plan, err := json.Marshal(map[string]string{"Project": root, "Config": root, "DriverProfile": "continuation"})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "plan.json"), plan, 0o600))
	rows := []string{`>{"type":"control_request","request_id":"init","request":` + initialize + `}`}
	rows = append(rows, startupFrames...)
	rows = append(rows,
		`>{"type":"user","session_id":"default","parent_tool_use_id":null,"message":{"role":"user","content":"first"}}`,
		`<{"type":"system","subtype":"init","session_id":"root","claude_code_version":"2.1.293"}`,
		`<{"type":"result","session_id":"root","subtype":"success","is_error":false,"result":"first"}`,
		`<{"type":"system","subtype":"session_state_changed","session_id":"root","state":"idle"}`,
		`>{"type":"user","session_id":"default","parent_tool_use_id":null,"uuid":"second-command","message":{"role":"user","content":"second"}}`,
		`<{"type":"command_lifecycle","session_id":"root","command_uuid":"second-command","uuid":"queued","state":"queued"}`,
		`<{"type":"command_lifecycle","session_id":"root","command_uuid":"second-command","uuid":"started","state":"started"}`,
		`<{"type":"result","session_id":"root","subtype":"success","is_error":false,"result":"second"}`,
		`<{"type":"command_lifecycle","session_id":"root","command_uuid":"second-command","uuid":"completed","state":"completed"}`)
	capture := recordedCapture(t, rows)
	source := filepath.Join(root, "raw", "raw.jsonl")
	require.NoError(t, os.WriteFile(source, []byte(capture), 0o600))
	session, err := mocktest.Prepare(t.TempDir(), "claude", []byte(capture), mocktest.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { verifyMockSession(t, session, "passed") })
	host := preparedHost(t, session)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, AcceptFlow(ctx, session, root, host, claude.ChildDetailPreserve, io.Discard))
}

func recordedCapture(t *testing.T, rows []string) string {
	t.Helper()
	var capture strings.Builder
	for i, row := range rows {
		direction := "s2c"
		if row[0] == '>' {
			direction = "c2s"
		}
		fmt.Fprintf(&capture, `{"ordinal":%d,"direction":%q,"channel":"protocol","epoch":1,"elapsedMs":0,"wire":%s}`+"\n", i+1, direction, row[1:])
	}
	return capture.String()
}

func preparedHost(t *testing.T, session *mocktest.Session) Host {
	t.Helper()
	config := ""
	for _, entry := range session.Env {
		if key, value, ok := strings.Cut(entry, "="); ok && key == "CLAUDE_CONFIG_DIR" {
			config = value
		}
	}
	require.NotEmpty(t, config)
	return Host{Workspace: session.Workspace, Config: config, Env: append([]string(nil), session.Env...)}
}

func verifyMockSession(t *testing.T, session *mocktest.Session, want string) {
	t.Helper()
	report, err := session.Report()
	require.NotNil(t, report)
	require.NoError(t, err)
	require.Equal(t, want, report.Status)
	require.NoError(t, session.Close())
}
