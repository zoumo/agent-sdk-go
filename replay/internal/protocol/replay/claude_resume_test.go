package replay

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/replay/internal/protocol/rawjson"
)

const (
	resumeSessionID = "2c75e946-1e60-4b0c-a9ca-ccbf73e5e962"
	recordedInputID = "eb99f73a-7023-4b7d-a5fa-761f1f4f4742"
	goInputID       = "8a6590a4-d470-4cad-819b-74b5bb796bef"
	recordedCWD     = "/sealed/cwd"
	workspaceCWD    = "/runtime/cwd"
)

func TestClaudeResumeStatusProjection(t *testing.T) {
	for _, tc := range []struct {
		name, identity, cwd, extra, wantError string
	}{
		{"exact native identity", resumeSessionID, recordedCWD, "", ""},
		{"different Session ID", recordedInputID, recordedCWD, "", "different native session"},
		{"different cwd", resumeSessionID, "/other", "", "sealed native workspace"},
		{"duplicate cwd", resumeSessionID, recordedCWD, `,{"label":"cwd","value":"/sealed/cwd"}`, "sealed native workspace"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := bindResumeStatusRequest(t)
			raw := fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":"recorded","response":{"sections":[{"rows":[{"label":"Session ID","value":%q},{"label":"cwd","value":%q} %s,{"label":"other","value":%q}]}],"unknown":9007199254740993}}}`,
				tc.identity, tc.cwd, tc.extra, recordedCWD)
			original := claudeResumeJSON(t, raw)
			got, err := a.server(original)
			require.Equal(t, raw, string(original.Raw()))
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			want := strings.Replace(strings.Replace(raw, `"request_id":"recorded"`, `"request_id":"live"`, 1),
				`"label":"cwd","value":"/sealed/cwd"`, `"label":"cwd","value":"/runtime/cwd"`, 1)
			require.Equal(t, want, string(got.Raw()))
		})
	}
}

func TestClaudeResumeOnlyProjectsItsGoSubmissionID(t *testing.T) {
	a := bindResumeStatusRequest(t)
	_, err := a.server(claudeResumeJSON(t, fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":"recorded","response":{"sections":[{"rows":[{"label":"Session ID","value":%q},{"label":"cwd","value":%q}]}]}}}`, resumeSessionID, recordedCWD)))
	require.NoError(t, err)
	expected := fmt.Sprintf(`{"type":"user","uuid":%q,"session_id":"","message":{"content":"continue"}}`, recordedInputID)
	actual := strings.Replace(expected, recordedInputID, goInputID, 1)
	_, err = a.client(claudeResumeJSON(t, expected), claudeResumeJSON(t, actual))
	require.NoError(t, err)
	original := fmt.Sprintf(`{"type":"result","session_id":%q,"uuid":%q,"user_message_uuid":%q,"user_message_uuids":[%q,%q],"other":%q}`, resumeSessionID, recordedInputID, recordedInputID, recordedInputID, resumeSessionID, recordedInputID)
	source := claudeResumeJSON(t, original)
	projected, err := a.server(source)
	require.NoError(t, err)
	require.Equal(t, original, string(source.Raw()))
	want := fmt.Sprintf(`{"type":"result","session_id":%q,"uuid":%q,"user_message_uuid":%q,"user_message_uuids":[%q,%q],"other":%q}`, resumeSessionID, recordedInputID, goInputID, goInputID, resumeSessionID, recordedInputID)
	require.Equal(t, want, string(projected.Raw()))
	require.NoError(t, a.complete())

	a = bindResumeStatusRequest(t)
	_, err = a.client(claudeResumeJSON(t, expected), claudeResumeJSON(t, actual))
	require.ErrorContains(t, err, "after the native status response")
}

func bindResumeStatusRequest(t *testing.T) adapter {
	t.Helper()
	a, err := newClaudeResumeAdapter(ClaudeResumeProjection{
		RecordedCWD: recordedCWD, Workspace: workspaceCWD, SessionID: resumeSessionID,
	}, nil)
	require.NoError(t, err)
	_, err = a.client(
		claudeResumeJSON(t, `{"type":"control_request","request_id":"recorded","request":{"subtype":"get_status"}}`),
		claudeResumeJSON(t, `{"type":"control_request","request_id":"live","request":{"subtype":"get_status"}}`),
	)
	require.NoError(t, err)
	return a
}

func claudeResumeJSON(t *testing.T, value string) rawjson.Value {
	t.Helper()
	parsed, err := rawjson.Parse([]byte(value))
	require.NoError(t, err)
	return parsed
}

func TestClaudeExecutionFailureClaim(t *testing.T) {
	recorded := `{"type":"control_request","request_id":"old","request":{"subtype":"claim_session","cwd":"/sealed/cwd","include_initialize":true,"sdk_mcp_servers":[]}}`
	live := `{"type":"control_request","request_id":"new","request":{"subtype":"claim_session","cwd":"/runtime/cwd"}}`
	reply := `{"type":"control_response","response":{"request_id":"old","subtype":"success","response":{"status":"ok","cwd":"/sealed/cwd","session_id":"` + resumeSessionID + `"}}}`
	for _, tc := range []struct{ name, recorded, live, reply string }{
		{"claimed", recorded, live, reply},
		{"wrong workspace", recorded, strings.Replace(live, workspaceCWD, "/different", 1), reply},
		{"extra parameter", strings.Replace(recorded, "true", `true,"extra":1`, 1), live, reply},
		{"foreign reply", recorded, live, strings.Replace(reply, recordedCWD, "/different", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := newClaudeResumeAdapter(ClaudeResumeProjection{Claim: true, RecordedCWD: recordedCWD, Workspace: workspaceCWD}, nil)
			require.NoError(t, err)
			_, err = a.client(claudeResumeJSON(t, tc.recorded), claudeResumeJSON(t, tc.live))
			if tc.live != live || tc.recorded != recorded {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			got, err := a.server(claudeResumeJSON(t, tc.reply))
			if tc.reply != reply {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.JSONEq(t, strings.NewReplacer("old", "new", recordedCWD, workspaceCWD).Replace(reply), string(got.Raw()))
			require.Error(t, a.complete())
			input := `{"type":"user","uuid":"` + recordedInputID + `"}`
			_, err = a.client(claudeResumeJSON(t, input), claudeResumeJSON(t, strings.Replace(input, recordedInputID, goInputID, 1)))
			require.NoError(t, err)
			require.NoError(t, a.complete())
		})
	}
}
