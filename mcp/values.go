package mcp

import (
	"errors"
	"strings"

	"github.com/zoumo/agent-sdk-go/internal/envdecl"
	"github.com/zoumo/agent-sdk-go/processenv"
)

type (
	NamedValue   = processenv.NamedValue
	ValueSource  = processenv.ValueSource
	FileKeyRef   = processenv.FileKeyRef
	ImportSource = processenv.ImportSource
	FileRef      = processenv.FileRef
)

func Literal(name, value string) NamedValue { return processenv.Literal(name, value) }

// LiteralValues converts resolved entries into the flat representation that
// native providers accept. It rejects unresolved entries.
func LiteralValues(values []NamedValue) (map[string]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	result := make(map[string]string, len(values))
	for _, entry := range values {
		if entry.Value == nil || entry.ValueFrom != nil {
			return nil, &ValidationError{Reason: "mcp_value_unresolved", Message: "MCP value must be resolved before native conversion"}
		}
		result[entry.Name] = *entry.Value
	}
	return result, nil
}

func headerRules() envdecl.Rules {
	return envdecl.Rules{
		Field:     "headers",
		Key:       strings.ToLower,
		ValidName: envdecl.ValidFileKey,
		ValidValue: func(value string) bool {
			for _, character := range value {
				if (character < ' ' && character != '\t') || character == 0x7f {
					return false
				}
			}
			return true
		},
	}
}

func valueError(index int, err error) error {
	if validation, ok := errors.AsType[*envdecl.ValidationError](err); ok {
		message := validation.Message
		if validation.Reason == "file_system_required" {
			message = "relative paths require an MCP file system"
		}
		return invalidArgument(index, validation.Field, validation.Reason, message)
	}
	return err
}
