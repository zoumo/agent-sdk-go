package replay

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"

	"github.com/zoumo/agent-sdk-go/replay/internal/protocol/rawjson"
)

// ClaudeResumeProjection rebases the sealed cwd to this Go mock execution's
// materialized workspace. It never changes the recorded native session ID.
type ClaudeResumeProjection struct {
	RecordedCWD string
	Workspace   string
	SessionID   string
	Claim       bool
}

type claudeResumeAdapter struct {
	*claudeAdapter
	projection ClaudeResumeProjection
	workspace  rawjson.Value
	statusID   string
	statusSeen bool
	recordedID string
	liveID     rawjson.Value
}

var claudeReplayUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func newClaudeResumeAdapter(p ClaudeResumeProjection, compatibility *claudeMCPCompatibility) (adapter, error) {
	if !filepath.IsAbs(p.RecordedCWD) || filepath.Clean(p.RecordedCWD) != p.RecordedCWD ||
		!filepath.IsAbs(p.Workspace) || filepath.Clean(p.Workspace) != p.Workspace || (p.Claim && p.SessionID != "") || (!p.Claim && !claudeReplayUUID.MatchString(p.SessionID)) {
		return nil, errors.New("claude: resume projection has invalid sealed identity or workspace")
	}
	encoded, err := json.Marshal(p.Workspace)
	if err != nil {
		return nil, err
	}
	workspace, err := rawjson.Parse(encoded)
	if err != nil {
		return nil, err
	}
	return &claudeResumeAdapter{
		claudeAdapter: newClaudeAdapter(compatibility),
		projection:    p, workspace: workspace,
	}, nil
}

func (a *claudeResumeAdapter) client(expected, actual rawjson.Value) (bool, error) {
	switch stringMember(expected, "type") {
	case "control_request":
		subtype := stringMember(member(expected, "request"), "subtype")
		if a.projection.Claim && subtype != "initialize" && subtype != "claim_session" {
			return false, errors.New("claude: unexpected control in claimed session")
		}
		if subtype == "claim_session" && a.projection.Claim {
			var err error
			expected, err = a.projectClaim(expected)
			if err != nil {
				return false, err
			}
		}
		if subtype == "get_status" || (a.projection.Claim && subtype == "claim_session") {
			if a.statusID != "" || a.recordedID != "" {
				return false, errors.New("claude: resume must query native status once before its new input")
			}
			a.statusID = stringMember(expected, "request_id")
			if a.statusID == "" {
				return false, errors.New("claude: resume status has no request identity")
			}
		}
	case "user":
		if !a.statusSeen || a.recordedID != "" {
			return false, errors.New("claude: resume requires one new input after the native status response")
		}
		recorded, live := stringMember(expected, "uuid"), stringMember(actual, "uuid")
		if !claudeReplayUUID.MatchString(recorded) || !claudeReplayUUID.MatchString(live) {
			return false, errors.New("claude: resume input UUID is missing or invalid")
		}
		// Match every native input field except the per-call UUID allocated by
		// the new Go caller. Preserve the association in native deliveries.
		liveValue := member(actual, "uuid")
		var err error
		expected, err = expected.Replace([]string{"uuid"}, liveValue)
		if err != nil {
			return false, err
		}
		a.recordedID, a.liveID = recorded, liveValue
	}
	return a.claudeAdapter.client(expected, actual)
}

func (a *claudeResumeAdapter) server(expected rawjson.Value) (rawjson.Value, error) {
	kind := stringMember(expected, "type")
	if kind == "control_response" && a.statusID != "" &&
		stringMember(member(expected, "response"), "request_id") == a.statusID {
		status, err := a.projectStatus(expected)
		if err != nil {
			return rawjson.Value{}, err
		}
		a.statusSeen = true
		expected = status
	}
	if kind == "system" && stringMember(expected, "subtype") == "init" {
		if stringMember(expected, "session_id") != a.projection.SessionID || stringMember(expected, "cwd") != a.projection.RecordedCWD {
			return rawjson.Value{}, errors.New("recorded Claude resume init differs from the sealed native session")
		}
		var err error
		expected, err = expected.Replace([]string{"cwd"}, a.workspace)
		if err != nil {
			return rawjson.Value{}, err
		}
	}
	if a.recordedID != "" {
		var err error
		expected, err = a.projectPromptReferences(expected)
		if err != nil {
			return rawjson.Value{}, err
		}
	}
	return a.claudeAdapter.server(expected)
}

func (a *claudeResumeAdapter) projectStatus(frame rawjson.Value) (rawjson.Value, error) {
	response := member(frame, "response")
	if stringMember(response, "subtype") != "success" {
		return rawjson.Value{}, errors.New("recorded Claude resume status did not succeed")
	}
	if a.projection.Claim {
		body := member(response, "response")
		id := stringMember(body, "session_id")
		if a.statusSeen || stringMember(body, "status") != "ok" || !claudeReplayUUID.MatchString(id) ||
			stringMember(body, "cwd") != a.projection.RecordedCWD {
			return rawjson.Value{}, errors.New("claude: claim did not identify the sealed workspace and session")
		}
		a.projection.SessionID = id
		return frame.Replace([]string{"response", "response", "cwd"}, a.workspace)
	}
	var cwd rawjson.Value
	ids, cwds := 0, 0
	for _, section := range member(member(response, "response"), "sections").Elements() {
		for _, row := range member(section, "rows").Elements() {
			switch stringMember(row, "label") {
			case "Session ID":
				ids++
				if stringMember(row, "value") != a.projection.SessionID {
					return rawjson.Value{}, errors.New("recorded Claude status contains a different native session")
				}
			case "cwd":
				cwds++
				cwd = member(row, "value")
			}
		}
	}
	path, _ := cwd.String()
	if ids != 1 || cwds != 1 || path != a.projection.RecordedCWD {
		return rawjson.Value{}, errors.New("recorded Claude status does not identify the sealed native workspace")
	}
	return frame.ReplaceDescendant(cwd, a.workspace)
}

func (a *claudeResumeAdapter) projectPromptReferences(frame rawjson.Value) (rawjson.Value, error) {
	keys := []string{"user_message_uuid", "command_uuid"}
	if stringMember(frame, "type") == "user" {
		keys = append(keys, "uuid")
	}
	for _, key := range keys {
		if stringMember(frame, key) == a.recordedID {
			var err error
			frame, err = frame.Replace([]string{key}, a.liveID)
			if err != nil {
				return rawjson.Value{}, err
			}
		}
	}
	for i, item := range member(frame, "user_message_uuids").Elements() {
		if id, _ := item.String(); id == a.recordedID {
			// Resolve the index again after a preceding splice changes the tree.
			current := member(frame, "user_message_uuids").Elements()[i]
			var err error
			frame, err = frame.ReplaceDescendant(current, a.liveID)
			if err != nil {
				return rawjson.Value{}, err
			}
		}
	}
	return frame, nil
}

func (a *claudeResumeAdapter) complete() error {
	if !a.statusSeen || a.recordedID == "" {
		return errors.New("claude: resume replay omitted its native identity or new input")
	}
	return a.claudeAdapter.complete()
}

// The TS spare requests a fresh initialize response at claim time. Go
// already has initialization and sends only the workspace on the same claim.
func (a *claudeResumeAdapter) projectClaim(frame rawjson.Value) (rawjson.Value, error) {
	request := member(frame, "request")
	sealed, err := json.Marshal(map[string]any{"subtype": "claim_session", "cwd": a.projection.RecordedCWD, "include_initialize": true, "sdk_mcp_servers": []string{}})
	if err != nil {
		return rawjson.Value{}, err
	}
	want, err := rawjson.Parse(sealed)
	if err != nil || !rawjson.Equal(request, want) {
		return rawjson.Value{}, errors.New("claude: unexpected sealed claim parameters")
	}
	live, err := json.Marshal(map[string]string{"subtype": "claim_session", "cwd": a.projection.Workspace})
	if err != nil {
		return rawjson.Value{}, err
	}
	projected, err := rawjson.Parse(live)
	if err != nil {
		return rawjson.Value{}, err
	}
	return frame.Replace([]string{"request"}, projected)
}
