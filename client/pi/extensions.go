package pi

import (
	"context"
	"encoding/json"
	"errors"
)

func (s *Session) recordStartupMCPError(line []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.startupComplete {
		return
	}
	var diagnostic struct{ Event, ExtensionPath string }
	if json.Unmarshal(line, &diagnostic) == nil && diagnostic.Event == "register_mcp_server" {
		if s.failedMCPRegistrations == nil {
			s.failedMCPRegistrations = make(map[string]bool)
		}
		s.failedMCPRegistrations[diagnostic.ExtensionPath] = true
	}
}

// StartupMCPRegistrationFailed reports a register_mcp_server error attributed
// to the given extension before the initial get_state response.
func (s *Session) StartupMCPRegistrationFailed(extensionPath string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failedMCPRegistrations[extensionPath]
}

// Command identifies a slash command visible to the current Pi session.
type Command struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Source      string          `json:"source"`
	SourceInfo  json.RawMessage `json:"sourceInfo"`
}

// Commands reads the extension commands, prompt templates, and skills Pi exposes.
func (s *Session) Commands(ctx context.Context) ([]Command, error) {
	raw, err := s.request(ctx, "get_commands", nil)
	if err != nil {
		return nil, err
	}
	var result struct {
		Commands []Command `json:"commands"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, &DispatchError{Sent: true, Err: err}
	}
	if result.Commands == nil {
		return nil, &DispatchError{Sent: true, Err: errors.New("pi: get_commands response missing commands")}
	}
	return result.Commands, nil
}
