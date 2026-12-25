package claude

import (
	"bytes"
	"cmp"
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/zoumo/agent-sdk-go/client/claude/types"
	"github.com/zoumo/agent-sdk-go/internal/queue"
)

const modelListRequest = `{"type":"control_request","request_id":"model-list","request":{"subtype":"list_models"}}` + "\n"

// ModelOption is an enabled model reported by the Claude picker.
type ModelOption struct {
	Value                 string   `json:"value"`
	DisplayName           string   `json:"displayName"`
	Description           string   `json:"description"`
	SupportsEffort        bool     `json:"supportsEffort"`
	SupportedEffortLevels []string `json:"supportedEffortLevels"`
	Disabled              bool     `json:"disabled"`
}

// ListModels runs an isolated Claude control probe, without opening a Session.
// It uses CLIPath, WorkDir, Env and InitializeTimeout. It rejects extra launch
// arguments, which could supply a prompt or attach to an existing Session.
func ListModels(ctx context.Context, options Options) ([]ModelOption, error) {
	if ctx == nil {
		return nil, queue.ErrNilContext
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(options.Args) != 0 {
		return nil, fmt.Errorf("%w: list_models cannot use extra launch arguments", ErrInvalidInput)
	}
	env, err := options.launchEnvironment()
	if err != nil {
		return nil, err
	}
	timeout := options.InitializeTimeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var output modelListOutput
	command := exec.CommandContext(probeCtx, cmp.Or(options.CLIPath, "claude"),
		"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--no-session-persistence", "--strict-mcp-config", "--settings", `{"disableAllHooks":true}`)
	command.Dir, command.Env = options.WorkDir, env
	command.Stdin, command.Stdout = strings.NewReader(modelListRequest), &output
	command.WaitDelay = time.Second
	prepareProcess(command)
	command.Cancel = func() error { return terminateProcess(command, true) }
	if err := command.Start(); err != nil {
		return nil, &Error{Op: "list_models", Err: err}
	}
	waitErr := command.Wait()
	if err := terminateProcess(command, true); err != nil && !processAlreadyGone(err) {
		waitErr = errors.Join(waitErr, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := errors.Join(waitErr, probeCtx.Err()); err != nil {
		return nil, &Error{Op: "list_models", Err: err}
	}
	return parseModelList(output.buffer.Bytes())
}

type modelListOutput struct{ buffer bytes.Buffer }

func (output *modelListOutput) Write(data []byte) (int, error) {
	const limit = 4 << 20
	if len(data) > limit-output.buffer.Len() {
		return 0, &ResourceLimitError{Resource: "list_models stdout bytes", Limit: limit}
	}
	return output.buffer.Write(data)
}

func parseModelList(output []byte) ([]ModelOption, error) {
	var response *types.ControlResponseData
	for line := range bytes.SplitSeq(output, []byte("\n")) {
		var envelope struct {
			Type string `json:"type"`
		}
		if jsonv2.Unmarshal(line, &envelope) != nil || envelope.Type != "control_response" {
			continue
		}
		var frame types.ControlResponse
		if err := jsonv2.Unmarshal(line, &frame); err != nil {
			return nil, fmt.Errorf("%w: malformed list_models control response", ErrProtocol)
		}
		if frame.Response.RequestID != "model-list" {
			continue
		}
		if response != nil {
			return nil, fmt.Errorf("%w: duplicate list_models control response", ErrProtocol)
		}
		response = &frame.Response
	}
	if response == nil {
		return nil, fmt.Errorf("%w: missing list_models control response", ErrProtocol)
	}
	if response.Subtype == "error" {
		rejected := &ControlError{RequestID: response.RequestID, Subtype: "list_models", Message: response.Error}
		switch response.Error {
		case "Unsupported control request subtype", "Unsupported control request subtype: list_models":
			return nil, fmt.Errorf("%w: %w", ErrUnsupported, rejected)
		}
		return nil, rejected
	}

	var payload struct {
		Models []ModelOption `json:"models"`
	}
	if err := jsonv2.Unmarshal(response.Response, &payload); err != nil || payload.Models == nil {
		return nil, fmt.Errorf("%w: missing or malformed list_models array", ErrProtocol)
	}
	models := payload.Models[:0]
	for _, model := range payload.Models {
		if model.Disabled {
			continue
		}
		if strings.TrimSpace(model.Value) == "" {
			return nil, fmt.Errorf("%w: missing list_models model value", ErrProtocol)
		}
		for _, effort := range model.SupportedEffortLevels {
			if strings.TrimSpace(effort) == "" {
				return nil, fmt.Errorf("%w: empty list_models effort level", ErrProtocol)
			}
		}
		models = append(models, model)
	}
	return models, nil
}
