package claudesim

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/client/claude/types"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/mocktest"
)

type admissionPlan struct {
	DriverProfile string
	Scenario      struct {
		Prompts    []string
		Parameters struct {
			AdditionalSystemPrompt struct{ Open, Resume string }
			MCPTransport, MCPTool  string
		}
	}
}

type admissionPhase struct {
	connection  string
	captureDir  string
	prompts     []string
	options     claude.SessionOptions
	wantResults []string
	allowPeriod bool
	mcp         *admissionTool
}

type admissionPhaseResult struct {
	initialize  *types.InitializeOptions
	sessionID   string
	executionID string
	host        Host
	replies     []string
}

// AcceptAdmission exercises the native public Claude client for the initial
// connection and the unified Core for ordinary resume. Each phase checks SDK
// options against captured launch evidence before replaying its connection.
func AcceptAdmission(ctx context.Context, mock *mocktest.Session, root string, policy claude.ChildDetailPolicy, deliveries io.Writer) error {
	var plan admissionPlan
	if err := readAdmissionJSON(filepath.Join(root, "plan.json"), &plan); err != nil {
		return err
	}
	main := admissionPhase{
		connection: "main",
		captureDir: filepath.Join(root, "raw"),
		prompts:    plan.Scenario.Prompts,
		options:    claude.SessionOptions{ChildDetailPolicy: policy},
	}
	resume := plan.DriverProfile == "ordinary-resume" || plan.DriverProfile == "additional-system-prompt"
	connections := []string{"main"}
	if resume {
		connections = append(connections, "probe")
	}
	if !slices.Equal(mock.ConnectionIDs(), connections) {
		return fmt.Errorf("claude: %s has unexpected connections %v", plan.DriverProfile, mock.ConnectionIDs())
	}
	var probe admissionPhase
	if resume {
		if len(main.prompts) != 2 {
			return errors.New("claude: resume requires one prompt per connection")
		}
		probe = admissionPhase{
			connection: "probe",
			captureDir: filepath.Join(root, "remote-probe", "raw"),
			prompts:    main.prompts[1:],
			options:    claude.SessionOptions{ChildDetailPolicy: policy},
		}
		main.prompts = main.prompts[:1]
	}

	switch plan.DriverProfile {
	case "main-history-read":
		main.wantResults = []string{"quartz", "indigo"}
	case "ordinary-resume":
		const marker = "marble-river-617"
		if !strings.Contains(main.prompts[0], marker) || strings.Contains(probe.prompts[0], marker) {
			return errors.New("ordinary Claude resume does not independently test retained context")
		}
		main.wantResults = []string{"Ready"}
		main.allowPeriod = true
		probe.wantResults = []string{marker}
	case "additional-system-prompt":
		instructions := plan.Scenario.Parameters.AdditionalSystemPrompt
		main.options.AppendSystemPrompt = instructions.Open
		probe.options.AppendSystemPrompt = instructions.Resume
		open, err := admissionInstructionMarker(instructions.Open, main.prompts[0])
		if err != nil {
			return err
		}
		resumed, err := admissionInstructionMarker(instructions.Resume, probe.prompts[0])
		if err != nil {
			return err
		}
		if open == resumed || strings.Contains(main.prompts[0], resumed) || strings.Contains(probe.prompts[0], open) {
			return errors.New("claude: append instructions need two independently observable markers")
		}
		main.wantResults, probe.wantResults = []string{open}, []string{resumed}
	case "mcp-stdio", "mcp-streamable-http":
		var err error
		main, err = admissionMCPPhase(main, plan)
		if err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported Claude admission profile %q", plan.DriverProfile)
	}

	out := json.NewEncoder(deliveries)
	opened, err := runAdmissionPhase(ctx, mock, main, out)
	if err != nil {
		return fmt.Errorf("claude: %s main: %w", plan.DriverProfile, err)
	}
	if main.mcp != nil {
		return projectAdmissionMCP(ctx, main, opened, out)
	}
	if plan.DriverProfile == "additional-system-prompt" {
		if err := out.Encode(map[string]any{
			"kind": "open-instruction", "connection": "main", "sessionId": opened.sessionID,
			"instruction": main.options.AppendSystemPrompt, "result": opened.replies[0],
		}); err != nil {
			return err
		}
	}
	if plan.DriverProfile == "main-history-read" {
		return checkAdmissionHistory(ctx, root, opened, main.prompts, out)
	}
	if resume {
		probe.options.ResumeID = opened.sessionID
		if err := runAdmissionResume(ctx, mock.Dir, root, opened, probe, out); err != nil {
			return fmt.Errorf("claude: %s probe: %w", plan.DriverProfile, err)
		}
	}
	return nil
}

func admissionInstructionMarker(instruction, prompt string) (string, error) {
	marker, ok := strings.CutPrefix(instruction, "Reply with only ")
	marker, punctuated := strings.CutSuffix(marker, ".")
	if !ok || !punctuated || marker == "" || strings.ContainsAny(marker, " \t\n") || strings.Contains(prompt, marker) {
		return "", errors.New("invalid independent Claude system instruction marker")
	}
	return marker, nil
}

func runAdmissionPhase(
	ctx context.Context, mock *mocktest.Session, phase admissionPhase, out *json.Encoder,
) (result admissionPhaseResult, err error) {
	if len(phase.prompts) == 0 || (phase.mcp == nil && len(phase.prompts) != len(phase.wantResults)) {
		return result, errors.New("claude: admission prompt/result count differs")
	}
	init, inputs, err := admissionInputs(phase.captureDir, phase.prompts)
	if err != nil {
		return result, err
	}
	phase.options.Initialize = &init
	result.initialize = &init
	if err := checkAdmissionArgs(phase); err != nil {
		return result, err
	}
	session, run, closed, err := openStreamSessionOnConnection(ctx, mock, phase.connection, "", phase.options, nil)
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, finishStream(session, run, closed)) }()
	host, err := executionHostFromRun(run)
	if err != nil {
		return result, err
	}
	if run.Start.ConnectionID != phase.connection {
		return result, errors.New("claude: replay started a different connection")
	}
	result.host, result.executionID = host, run.Start.ExecutionID
	if session.RequestedResumeID() != phase.options.ResumeID {
		return result, errors.New("claude: public SDK requested a different resume ID")
	}
	for i, input := range inputs {
		submission, err := session.Submit(ctx, claude.Input{User: &input})
		if err != nil {
			return result, err
		}
		if !submission.Written {
			return result, errors.New("claude: input was not completely written")
		}
		for {
			event, err := readAdmissionEvent(ctx, session, phase.connection, out)
			if err != nil {
				return result, err
			}
			if phase.mcp != nil {
				if err := phase.mcp.observe(event); err != nil {
					return result, err
				}
			}
			if event == nil || event.Result == nil || event.ParentToolUseID != nil {
				continue
			}
			reply := strings.TrimSpace(event.Result.Result)
			id, bound := session.SessionID()
			if !bound || id != event.SessionID || event.Result.IsError || event.Subtype != "success" ||
				(result.sessionID != "" && result.sessionID != id) ||
				(phase.options.ResumeID != "" && phase.options.ResumeID != id) {
				return result, errors.New("claude: terminal did not confirm the successful original session")
			}
			if phase.mcp != nil {
				if err := phase.mcp.check(id, input.Message.Content, reply); err != nil {
					return result, err
				}
			} else if reply != phase.wantResults[i] && (!phase.allowPeriod || reply != phase.wantResults[i]+".") {
				return result, fmt.Errorf("claude: reply for turn %d differs from the scenario marker", i+1)
			}
			result.sessionID = id
			result.replies = append(result.replies, reply)
			break
		}
	}
	for {
		event, err := readAdmissionEvent(ctx, session, phase.connection, out)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return result, err
		}
		if event != nil && event.Result != nil {
			return result, errors.New("claude: emitted an unexpected additional result")
		}
	}
	return result, nil
}

func readAdmissionEvent(ctx context.Context, session *claude.Session, connection string, out *json.Encoder) (*claude.Event, error) {
	record, err := session.Receive(ctx)
	if err != nil {
		return nil, err
	}
	if record.Request != nil {
		return nil, errors.New("unexpected request in Claude admission recording")
	}
	if err := out.Encode(struct {
		Connection string              `json:"connection"`
		Kind       claude.ReceivedKind `json:"kind"`
		Raw        string              `json:"raw,omitempty"`
	}{connection, record.Kind, string(record.Raw)}); err != nil {
		return nil, err
	}
	return record.Event, nil
}

func admissionInputs(dir string, prompts []string) (init types.InitializeOptions, inputs []types.UserInput, _ error) {
	return scanAdmissionInputs(dir, prompts, nil)
}

func scanAdmissionInputs(dir string, prompts []string, resume *admissionPhase) (init types.InitializeOptions, inputs []types.UserInput, _ error) {
	raw, err := os.Open(filepath.Join(dir, "raw.jsonl"))
	if err != nil {
		return init, nil, err
	}
	defer raw.Close()
	scanner := bufio.NewScanner(raw)
	scanner.Buffer(make([]byte, 4096), 16<<20)
	initialized := false
	controls := []string{"get_settings", "get_status"}
	controlCount, terminalCount := 0, 0
	for scanner.Scan() {
		var frame struct {
			Direction string
			Wire      json.RawMessage
		}
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
			return init, nil, err
		}
		var wire struct {
			Type, Subtype, Result string
			IsError               *bool   `json:"is_error"`
			SessionID             string  `json:"session_id"`
			ParentToolUseID       *string `json:"parent_tool_use_id"`
			Request               struct{ Subtype string }
		}
		if err := json.Unmarshal(frame.Wire, &wire); err != nil {
			return init, nil, err
		}
		if frame.Direction != "c2s" {
			if resume != nil && wire.Type == "result" && wire.ParentToolUseID == nil {
				if len(inputs) != 1 || terminalCount != 0 || wire.SessionID != resume.options.ResumeID ||
					wire.IsError == nil || *wire.IsError || wire.Subtype != "success" || strings.TrimSpace(wire.Result) != resume.wantResults[0] {
					return init, nil, errors.New("recorded Claude resume did not complete its own new turn with the expected result")
				}
				terminalCount++
			}
			continue
		}
		switch wire.Type {
		case "control_request":
			if initialized && resume != nil && len(inputs) == 0 &&
				controlCount < len(controls) && wire.Request.Subtype == controls[controlCount] {
				controlCount++
				continue
			}
			if initialized || wire.Request.Subtype != "initialize" {
				return init, nil, errors.New("unexpected client control in Claude admission recording")
			}
			var control struct{ Request json.RawMessage }
			if err := json.Unmarshal(frame.Wire, &control); err != nil {
				return init, nil, err
			}
			init, err = decodeInitialize(control.Request)
			if err != nil {
				return init, nil, err
			}
			initialized = true
		case "user":
			var input types.UserInput
			if err := json.Unmarshal(frame.Wire, &input); err != nil {
				return init, nil, err
			}
			if !initialized || (resume != nil && controlCount != len(controls)) || len(inputs) >= len(prompts) || input.Message.Role != "user" ||
				admissionText(input.Message.Content) != prompts[len(inputs)] ||
				(input.ShouldQuery != nil && !*input.ShouldQuery) {
				return init, nil, errors.New("recorded Claude user input differs from its case prompt")
			}
			inputs = append(inputs, input)
		default:
			return init, nil, errors.New("unexpected client frame in Claude admission recording")
		}
	}
	if err := scanner.Err(); err != nil {
		return init, nil, err
	}
	if !initialized || len(inputs) != len(prompts) || (resume != nil && terminalCount != 1) {
		return init, nil, errors.New("claude: admission recording omits initialization or a case prompt")
	}
	return init, inputs, nil
}

func checkAdmissionHistory(ctx context.Context, root string, result admissionPhaseResult, prompts []string, out *json.Encoder) error {
	scope := claude.SessionQueryScope{ConfigDir: result.host.Config, ProjectDir: result.host.Workspace}
	page, err := claude.GetSessionMessages(ctx, result.sessionID, claude.SessionMessagesOptions{Scope: scope})
	if err != nil {
		return err
	}
	receipts, err := savedHistoryExpectations(root, result.sessionID)
	if err != nil {
		return err
	}
	var saved []claude.SessionMessage
	if len(receipts) != 1 || json.Unmarshal(receipts[0]["get_session_messages"], &saved) != nil ||
		page.Coverage.Status != "complete" || page.Coverage.SessionID != result.sessionID || len(page.Messages) != len(saved) {
		return errors.New("claude: main history lacks its exact saved-session binding")
	}
	index := 0
	for i, message := range page.Messages {
		expected := saved[i]
		if message.UUID != expected.UUID || message.SessionID != expected.SessionID ||
			message.Type != expected.Type || !sameJSON(message.Message, expected.Message) {
			return errors.New("claude: history order, native identity or content differs")
		}
		var content types.Message
		if err := json.Unmarshal(message.Message, &content); err != nil {
			return err
		}
		plain := strings.TrimSpace(admissionText(content.Content))
		if message.Type == "assistant" && plain == "" {
			continue // Claude can store a separate thinking-only row.
		}
		if index >= 2*len(prompts) {
			return errors.New("claude: history has more than the two selected turns")
		}
		role, want := "user", prompts[index/2]
		if index%2 == 1 {
			role, want = "assistant", result.replies[index/2]
		}
		if message.Type != role || content.Role != role || plain != want {
			return errors.New("claude: saved user/assistant text differs from the ordered live turns")
		}
		index++
	}
	if index != 2*len(prompts) {
		return errors.New("claude: saved history omits one of the two selected turns")
	}
	return out.Encode(map[string]any{
		"kind": "ordered-main-history", "sessionId": result.sessionID, "messages": index, "readInputs": 0,
	})
}

func admissionText(content types.Content) string {
	if content.Text != nil {
		return *content.Text
	}
	var text strings.Builder
	for _, block := range content.Blocks {
		if block.Text != nil {
			text.WriteString(block.Text.Text)
		}
	}
	return text.String()
}

func readAdmissionJSON(path string, value any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, value)
}
