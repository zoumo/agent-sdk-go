package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// DynamicTool defines one application-hosted tool for an Open or Resume.
type DynamicTool struct {
	Name        string
	Description string
	InputSchema json.RawMessage
	// Handler runs in the caller's process under the native request context.
	// It validates arguments and enforces business authorization. On error,
	// only the returned text is exposed to the model. Empty text selects a
	// generic failure message. A panic selects the same generic message.
	Handler func(context.Context, json.RawMessage) (string, error)
}

var dynamicToolName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func validateDynamicTools(tools []DynamicTool) error {
	if len(tools) == 0 {
		return nil
	}
	names := make(map[string]struct{}, len(tools))
	for i, tool := range tools {
		if problem := dynamicToolProblem(tool, names); problem != "" {
			return invalidArgument(ErrorReasonDynamicToolInvalid, fmt.Sprintf("dynamic tool %d: %s", i, problem))
		}
		names[tool.Name] = struct{}{}
	}
	return nil
}

func dynamicToolProblem(tool DynamicTool, names map[string]struct{}) string {
	if !dynamicToolName.MatchString(tool.Name) {
		return "name must contain 1 to 64 ASCII letters, digits, underscores, or hyphens"
	}
	if _, duplicate := names[tool.Name]; duplicate {
		return "name must be unique"
	}
	if !utf8.ValidString(tool.Description) || strings.TrimSpace(tool.Description) == "" {
		return "description must contain non-whitespace UTF-8 text"
	}
	if tool.Handler == nil {
		return "handler is required"
	}
	var fields map[string]json.RawMessage
	var schemaType string
	if !utf8.Valid(tool.InputSchema) || json.Unmarshal(tool.InputSchema, &fields) != nil ||
		json.Unmarshal(fields["type"], &schemaType) != nil || schemaType != "object" {
		return "input schema must be a JSON object with type object"
	}
	return ""
}
