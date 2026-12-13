package pisim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/zoumo/agent-sdk-go/client/pi"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/mocktest"
)

// AcceptBash checks the native tool and settlement ordering of the external
// Pi capture. The real detached process is observed separately at record time.
func AcceptBash(ctx context.Context, mock *mocktest.Session, observations io.Writer) (err error) {
	run, err := mock.NewRun(ctx, mocktest.RunOptions{NativeArgs: []string{"--mode", "rpc"}})
	if err != nil {
		if run != nil {
			err = errors.Join(err, run.Abort())
		}
		return err
	}
	defer func() { err = errors.Join(err, run.CloseSDK(), run.WaitError(ctx)) }()
	session, err := pi.Attach(ctx, run.Writer, run.Reader, "")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, session.CloseAndDiscard()) }()

	output := json.NewEncoder(observations)
	for _, command := range []string{"/bin/sleep 3", "/bin/sleep 17.0606 </dev/null >/dev/null 2>&1 &"} {
		prompt := fmt.Sprintf("Use the bash tool once with the exact command `%s`. When the tool returns, reply BG06_PI_OK. Do not run any other commands.", command)
		if _, err := session.Prompt(ctx, prompt, nil, "steer"); err != nil {
			return err
		}
		toolID, err := expectBashSettlement(ctx, session, command)
		if err != nil {
			return err
		}
		if err := output.Encode(map[string]string{"command": command, "toolCallId": toolID, "observation": "bash-result-before-agent-settled"}); err != nil {
			return err
		}
	}
	return nil
}

func expectBashSettlement(ctx context.Context, session *pi.Session, command string) (string, error) {
	var toolID string
	var returned bool
	for {
		event, err := session.Receive(ctx)
		if err != nil {
			return "", err
		}
		switch event.Type {
		case "tool_execution_start", "tool_execution_end", "agent_settled":
		default:
			continue
		}
		var native struct {
			ToolName   string
			ToolCallID string
			IsError    bool
			Aborted    bool
			Args       struct{ Command string }
		}
		if err := json.Unmarshal(event.Raw, &native); err != nil {
			return "", err
		}
		switch event.Type {
		case "tool_execution_start":
			if toolID != "" || native.ToolName != "bash" || native.Args.Command != command || native.ToolCallID == "" {
				return "", errors.New("Pi issued a different Bash call")
			}
			toolID = native.ToolCallID
		case "tool_execution_end":
			if toolID == "" || native.ToolCallID != toolID || native.IsError || returned {
				return "", errors.New("Pi did not return a successful result for the original Bash call")
			}
			returned = true
		case "agent_settled":
			if !returned || native.Aborted {
				return "", errors.New("Pi settled before the Bash result")
			}
			return toolID, nil
		}
	}
}
