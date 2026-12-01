package agent_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestDynamicToolRegistrationValidation(t *testing.T) {
	tool := agent.DynamicTool{
		Name: "_Read-1", Description: "Read a value",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"n":{"type":"integer"}}}`),
		Handler:     func(context.Context, json.RawMessage) (string, error) { return "value", nil },
	}
	cwd := t.TempDir()
	caseVariant := tool
	caseVariant.Name = "_read-1"
	require.NoError(t, (agent.OpenOptions{Cwd: cwd, DynamicTools: []agent.DynamicTool{tool, caseVariant}}).Validate())
	assert.NoError(t, (agent.OpenOptions{Cwd: cwd, DynamicTools: []agent.DynamicTool{}}).Validate())
	tooLong := tool
	tooLong.Name = strings.Repeat("a", 64)
	require.NoError(t, (agent.OpenOptions{Cwd: cwd, DynamicTools: []agent.DynamicTool{tooLong}}).Validate())
	for _, tc := range []struct {
		name   string
		change func(*agent.DynamicTool)
	}{
		{"empty name", func(x *agent.DynamicTool) { x.Name = "" }},
		{"long name", func(x *agent.DynamicTool) { x.Name = strings.Repeat("a", 65) }},
		{"non-ASCII name", func(x *agent.DynamicTool) { x.Name = "écho" }},
		{"dot in name", func(x *agent.DynamicTool) { x.Name = "one.two" }},
		{"empty description", func(x *agent.DynamicTool) { x.Description = " \t" }},
		{"bad description encoding", func(x *agent.DynamicTool) { x.Description = "\xff" }},
		{"missing handler", func(x *agent.DynamicTool) { x.Handler = nil }},
		{"missing schema", func(x *agent.DynamicTool) { x.InputSchema = nil }},
		{"malformed schema", func(x *agent.DynamicTool) { x.InputSchema = json.RawMessage(`{"type":"object"`) }},
		{"non-object schema", func(x *agent.DynamicTool) { x.InputSchema = json.RawMessage(`null`) }},
		{"schema type missing", func(x *agent.DynamicTool) { x.InputSchema = json.RawMessage(`{"TYPE":"object"}`) }},
		{"schema type not object", func(x *agent.DynamicTool) { x.InputSchema = json.RawMessage(`{"type":["object"]}`) }},
		{"bad schema encoding", func(x *agent.DynamicTool) {
			x.InputSchema = json.RawMessage("{\"type\":\"object\",\"title\":\"\xff\"}")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			invalid := tool
			tc.change(&invalid)
			options := agent.ResumeOptions{SessionID: "saved", OpenOptions: agent.OpenOptions{Cwd: cwd, DynamicTools: []agent.DynamicTool{invalid}}}
			var classified *agent.Error
			require.ErrorAs(t, options.Validate(), &classified)
			assert.Equal(t, agent.ErrorInvalidArgument, classified.Code)
			assert.Equal(t, agent.ErrorReasonDynamicToolInvalid, classified.Reason)
		})
	}
	assert.Equal(t, agent.ErrorInvalidArgument,
		agent.CodeOf((agent.OpenOptions{Cwd: cwd, DynamicTools: []agent.DynamicTool{tool, tool}}).Validate()))
}
