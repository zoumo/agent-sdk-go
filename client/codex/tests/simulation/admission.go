package codexsim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/zoumo/agent-sdk-go/agent"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
	"github.com/zoumo/agent-sdk-go/client/codex/types"
	recording "github.com/zoumo/agent-sdk-go/internal/testsupport/codex/replay"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/codexstream"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/mocktest"
	"github.com/zoumo/agent-sdk-go/mcp"
	"github.com/zoumo/agent-sdk-go/processenv"
)

type admissionPlan struct {
	CaseID   string `json:"caseId"`
	Model    string
	Prompts  []string
	Scenario struct {
		Parameters struct {
			AdditionalSystemPrompt struct{ Open, Resume string }
			MCPTransport           string
			MCPTool                string
		}
	}
}

const (
	admissionMCPServer = "admission_fixture"
	admissionMCPTool   = "replay_token"
)

// AcceptAdmission checks the new Codex contracts using the unified Core and
// Session APIs over the strict, in-process mock. No MCP service is started in replay.
func AcceptAdmission(ctx context.Context, mock *mocktest.Session, root, raw string, deliveries io.Writer) (err error) {
	var plan admissionPlan
	b, err := os.ReadFile(filepath.Join(root, "plan.json"))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &plan); err != nil {
		return err
	}
	wantPrompts := 1
	switch plan.CaseID {
	case "SDK-CASE-043", "SDK-CASE-044", "SDK-CASE-045":
		wantPrompts = 2
	case "SDK-CASE-031", "SDK-CASE-046", "SDK-CASE-047":
	case "SDK-CASE-065":
		if plan.Model != "group/free-worker" {
			return errors.New("codex: unexpected model for the execution failure case")
		}
	default:
		return errors.New("unsupported Codex admission case")
	}
	if len(plan.Prompts) != wantPrompts || slices.ContainsFunc(plan.Prompts, func(text string) bool {
		return strings.TrimSpace(text) == ""
	}) {
		return errors.New("invalid Codex admission prompts")
	}

	file, err := os.Open(raw)
	if err != nil {
		return err
	}
	frames, err := recording.Decode(file)
	_ = file.Close()
	if err != nil || len(frames) == 0 {
		return errors.Join(err, errors.New("missing Codex admission frames"))
	}
	var init struct {
		Method string
		Params types.InitializeParams
	}
	if err := json.Unmarshal(frames[0].Wire, &init); err != nil || init.Method != "initialize" {
		return errors.Join(err, errors.New("missing Codex initialize"))
	}
	var start types.ThreadStartParams
	var resumeEffort string
	var terminalRefresh chan struct{}
	for _, frame := range frames {
		if frame.Direction != "c2s" {
			continue
		}
		var request struct {
			Method string
			Params json.RawMessage
		}
		if err := json.Unmarshal(frame.Wire, &request); err != nil {
			return err
		}
		if request.Method == "thread/start" {
			if err := json.Unmarshal(request.Params, &start); err != nil {
				return err
			}
		}
		if plan.CaseID == "SDK-CASE-044" && request.Method == "thread/resume" {
			var resume types.ThreadResumeParams
			if err := json.Unmarshal(request.Params, &resume); err != nil {
				return err
			}
			config, _ := resume.Config.Get()
			if raw, ok := config["model_reasoning_effort"]; ok {
				if err := json.Unmarshal(raw, &resumeEffort); err != nil {
					return fmt.Errorf("decode recorded resume effort: %w", err)
				}
			}
		}
		if request.Method == "thread/backgroundTerminals/list" && terminalRefresh == nil {
			terminalRefresh = make(chan struct{}, 1)
		}
	}
	cwd, _ := start.Cwd.Get()
	if !filepath.IsAbs(cwd) {
		return errors.New("missing recorded absolute thread workspace")
	}
	var server *mcp.Server
	var token string
	if plan.CaseID == "SDK-CASE-046" || plan.CaseID == "SDK-CASE-047" {
		config, _ := start.Config.Get()
		server, token, err = admissionMCP(plan, config["mcp_servers."+admissionMCPServer])
		if err != nil {
			return err
		}
	}

	var snapshot json.RawMessage
	if plan.CaseID == "SDK-CASE-044" || plan.CaseID == "SDK-CASE-045" {
		snapshot, err = legacyResumeSnapshot(frames)
		if err != nil {
			return err
		}
	}

	run, err := mock.NewRun(ctx, mocktest.RunOptions{
		NativeArgs: []string{"app-server", "--listen", "stdio://"},
	})
	if err != nil {
		return err
	}
	writer := &admissionWriter{WriteCloser: run.Writer, terminalRefresh: terminalRefresh}
	reader := run.Reader
	if snapshot != nil {
		input, replies := io.Pipe()
		defer input.Close()
		reader = input
		writer.replies = replies
		go forwardRecordedFrames(run.Reader, replies)
	}
	var waits atomic.Int32
	core := codexstream.NewCore(agentcodex.Config{
		Launch:     &agentcodex.LaunchOptions{Env: processenv.Complete(run.Environment()), Dir: run.Start.ProtocolCwd},
		Initialize: init.Params,
	}, codexstream.Transport{
		Reader: reader,
		Writer: writer,
		Stderr: run.Stderr,
		Wait: func(ctx context.Context) error {
			waits.Add(1)
			return run.WaitError(ctx)
		},
	}, nil)
	if _, err := core.Start(ctx); err != nil {
		return errors.Join(err, run.Abort())
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, core.Stop(context.WithoutCancel(ctx)))
		}
	}()

	options := agent.OpenOptions{Cwd: cwd}
	options.Config.Model = plan.Model
	if server != nil {
		options.MCPServers = []mcp.Server{*server}
	}
	if plan.CaseID == "SDK-CASE-045" {
		instructions := plan.Scenario.Parameters.AdditionalSystemPrompt
		if strings.TrimSpace(instructions.Open) == "" || strings.TrimSpace(instructions.Resume) == "" || instructions.Open == instructions.Resume {
			return errors.New("missing or identical additional system instructions")
		}
		options.AdditionalSystemPrompt = instructions.Open
	}
	session, err := core.Open(ctx, options)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, session.Close(context.WithoutCancel(ctx)))
		}
	}()
	originalID := session.ID()
	stream, err := session.Events()
	if err != nil {
		return err
	}
	out := json.NewEncoder(deliveries)
	if plan.CaseID == "SDK-CASE-065" {
		if err := runFailureTurn(ctx, session, stream, plan.Prompts[0], out); err != nil {
			return err
		}
		if err := writer.waitForRefresh(ctx); err != nil {
			return err
		}
		if err := session.Close(ctx); err != nil {
			return err
		}
		if err := session.Wait(ctx); err != nil {
			return err
		}
		if err := core.Stop(ctx); err != nil {
			return err
		}
		if err := core.Wait(ctx); err != nil {
			return err
		}
		for {
			event, err := stream.Next(ctx)
			if errors.Is(err, io.EOF) {
				if waits.Load() != 1 {
					return errors.New("codex: failure replay did not wait for its only transport")
				}
				return nil
			}
			if err != nil {
				return err
			}
			if err := out.Encode(event); err != nil {
				return err
			}
		}
	}
	first, err := writer.runAdmissionTurn(ctx, session, stream, plan.Prompts[0], server != nil, token, out)
	if err != nil {
		return err
	}

	switch plan.CaseID {
	case "SDK-CASE-043":
		second, err := writer.runAdmissionTurn(ctx, session, stream, plan.Prompts[1], false, "", out)
		if err != nil {
			return err
		}
		if first.id == second.id || !admissionText(first.text, "quartz") || !admissionText(second.text, "indigo") {
			return errors.New("unexpected main history setup results")
		}
		if err := session.Close(ctx); err != nil {
			return err
		}
		if err := checkAdmissionHistory(ctx, core, originalID, plan.Prompts, first, second, out); err != nil {
			return err
		}
	case "SDK-CASE-044", "SDK-CASE-045":
		firstWant, secondWant := "Ready", "marble-river-617"
		if plan.CaseID == "SDK-CASE-045" {
			firstWant, secondWant = "CEDAR_OPEN_045", "WILLOW_RESUME_045"
			options.AdditionalSystemPrompt = plan.Scenario.Parameters.AdditionalSystemPrompt.Resume
		} else {
			// Older 044 requests omit this override even when the response reports an effort.
			options.Config.Effort = resumeEffort
		}
		if !admissionText(first.text, firstWant) {
			return errors.New("unexpected result before ordinary resume")
		}
		if err := session.Close(ctx); err != nil {
			return err
		}
		if snapshot != nil {
			writer.probe.Store(&resumeProbe{id: originalID, thread: snapshot})
		}
		resumed, err := core.Resume(ctx, agent.ResumeOptions{SessionID: originalID, OpenOptions: options})
		if err != nil {
			return err
		}
		session = resumed
		if snapshot != nil {
			if writer.probe.Load() != nil {
				return errors.New("missing pre-resume thread/read")
			}
			if err := out.Encode(map[string]any{"method": "thread/read", "threadId": originalID, "provenance": "synthetic", "source": "thread/start"}); err != nil {
				return err
			}
		}
		if resumed.ID() != originalID {
			return errors.New("ordinary resume returned a different session")
		}
		resumedStream, err := resumed.Events()
		if err != nil {
			return err
		}
		if err := writer.waitForRefresh(ctx); err != nil {
			return err
		}
		second, err := writer.runAdmissionTurn(ctx, resumed, resumedStream, plan.Prompts[1], false, "", out)
		if err != nil {
			return err
		}
		if first.id == second.id || !admissionText(second.text, secondWant) {
			return errors.New("unexpected result after ordinary resume")
		}
	case "SDK-CASE-031":
		if err := session.Close(ctx); err != nil {
			return err
		}
		return checkAdmissionStop(ctx, core, session, stream, options, writer, &waits, out)
	}
	if err := session.Close(ctx); err != nil {
		return err
	}
	return core.Stop(ctx)
}

type admissionWriter struct {
	io.WriteCloser
	terminalRefresh chan struct{}
	closes          atomic.Int32
	replies         *io.PipeWriter
	probe           atomic.Pointer[resumeProbe]
}

// Discovery runs asynchronously after resume and turn completion. Let its
// request reach the strict peer before dispatching the next operation.
func (w *admissionWriter) waitForRefresh(ctx context.Context) error {
	if w.terminalRefresh == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-w.terminalRefresh:
		return nil
	}
}

func (w *admissionWriter) Close() error {
	w.closes.Add(1)
	return w.WriteCloser.Close()
}

type admissionTurn struct {
	id, text string
}

func admissionInput(text string) agent.Input {
	return agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: text}}}}
}

func admissionText(got, want string) bool { return strings.TrimSpace(got) == want }

func (w *admissionWriter) runAdmissionTurn(ctx context.Context, session agent.Session, stream agent.EventStream, prompt string, tools bool, token string, out *json.Encoder) (admissionTurn, error) {
	receipt, err := session.StartOrSteer(ctx, admissionInput(prompt))
	if err != nil {
		return admissionTurn{}, err
	}
	if receipt.Submission == "" {
		return admissionTurn{}, errors.New("the Core returned no turn identity")
	}
	result := admissionTurn{id: receipt.Submission}
	var observed admissionMCPObservation
	for {
		event, err := stream.Next(ctx)
		if err != nil {
			return admissionTurn{}, err
		}
		if event.SessionID != session.ID() || event.Replay != nil {
			return admissionTurn{}, errors.New("unexpected session or replay event in ordinary execution")
		}
		if err := out.Encode(event); err != nil {
			return admissionTurn{}, err
		}
		meta, _ := event.Meta["codex"].(map[string]any)
		turn, _ := meta["turnId"].(string)
		if turn != "" && turn != result.id {
			switch event.Payload.(type) {
			case agent.UsageUpdatePayload, agent.NativeEventPayload:
				// A resumed attachment can receive accounting and startup
				// notifications tied to a previous turn.
				continue
			default:
				return admissionTurn{}, fmt.Errorf("unexpected %s from a previous turn", event.Type())
			}
		}
		switch payload := event.Payload.(type) {
		case agent.AgentMessage:
			result.text = admissionContent(payload.Content)
		case agent.ToolCallPayload:
			if !tools {
				return admissionTurn{}, errors.New("unexpected tool call")
			}
			if err := observed.started(payload); err != nil {
				return admissionTurn{}, err
			}
		case agent.ToolResultPayload:
			if !tools {
				return admissionTurn{}, errors.New("unexpected tool result")
			}
			if err := observed.completed(payload); err != nil {
				return admissionTurn{}, err
			}
		case agent.StateUpdatePayload:
			// Resume can replay native attachment state such as notLoaded
			// while the app-server rebuilds the thread. Only a terminal
			// notification for the newly submitted turn completes the case.
			if meta["method"] != "turn/completed" || turn != result.id {
				continue
			}
			if payload.StopReason != "completed" || payload.Error != nil || strings.TrimSpace(result.text) == "" {
				return admissionTurn{}, errors.New("missing successful terminal result")
			}
			if tools && (observed.token == "" || (token != "" && token != observed.token) ||
				strings.Contains(prompt, observed.token) || !strings.Contains(result.text, observed.token)) {
				return admissionTurn{}, errors.New("assistant result did not corroborate the MCP token")
			}
			return result, w.waitForRefresh(ctx)
		case agent.InteractionRequestedPayload:
			return admissionTurn{}, errors.New("unexpected interaction during Codex admission")
		}
	}
}

func admissionContent(content []agent.ContentBlock) string {
	var text strings.Builder
	for _, part := range content {
		if part.Text != nil {
			text.WriteString(part.Text.Text)
		}
	}
	return text.String()
}

func checkAdmissionHistory(ctx context.Context, core *agentcodex.Core, thread string, prompts []string, first, second admissionTurn, out *json.Encoder) error {
	native, err := core.NativeClient()
	if err != nil {
		return err
	}
	read, err := native.ReadThread(ctx, types.ThreadReadParams{ThreadID: thread, IncludeTurns: types.Some(false)})
	if err != nil || read.Thread.ID != thread {
		return errors.Join(err, errors.New("read returned a different thread"))
	}
	page, err := native.ListThreadItems(ctx, types.ThreadItemsListParams{ThreadID: thread, SortDirection: types.Some(types.SortDirectionAsc)})
	if err != nil {
		return err
	}
	type message struct{ Turn, Role, Text string }
	var got []message
	for _, row := range page.Data {
		switch {
		case row.Item.UserMessage != nil:
			content := row.Item.UserMessage.Content
			if len(content) != 1 || content[0].Text == nil {
				return errors.New("unexpected saved user content")
			}
			got = append(got, message{row.TurnID, "user", content[0].Text.Text})
		case row.Item.AgentMessage != nil:
			got = append(got, message{row.TurnID, "assistant", row.Item.AgentMessage.Text})
		}
	}
	want := []message{
		{first.id, "user", prompts[0]},
		{first.id, "assistant", first.text},
		{second.id, "user", prompts[1]},
		{second.id, "assistant", second.text},
	}
	if !slices.Equal(got, want) {
		return errors.New("saved user and assistant messages differed from live order or contents")
	}
	return out.Encode(map[string]any{"savedMessages": got})
}

func checkAdmissionStop(ctx context.Context, core *agentcodex.Core, session agent.Session, stream agent.EventStream, options agent.OpenOptions, writer *admissionWriter, waits *atomic.Int32, out *json.Encoder) error {
	if err := session.Wait(ctx); err != nil {
		return err
	}
	for {
		_, err := stream.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	if _, err := session.StartOrSteer(ctx, admissionInput("closed session probe")); agent.CodeOf(err) != agent.ErrorClosed {
		return errors.New("closed session accepted another submission")
	}
	if writer.closes.Load() != 0 || waits.Load() != 0 {
		return errors.New("session close released the Core connection")
	}
	native, err := core.NativeClient()
	if err != nil {
		return err
	}
	read, err := native.ReadThread(ctx, types.ThreadReadParams{ThreadID: session.ID(), IncludeTurns: types.Some(false)})
	if err != nil || read.Thread.ID != session.ID() {
		return errors.Join(err, errors.New("the Core connection unavailable after Session Close"))
	}
	if err := core.Stop(ctx); err != nil {
		return err
	}
	if err := core.Stop(ctx); err != nil {
		return err
	}
	_, startErr := core.Start(ctx)
	_, openErr := core.Open(ctx, options)
	_, resumeErr := core.Resume(ctx, agent.ResumeOptions{SessionID: session.ID(), OpenOptions: options})
	for _, err := range []error{startErr, openErr, resumeErr} {
		var closed *agent.Error
		if !errors.As(err, &closed) || closed.Code != agent.ErrorClosed || closed.Reason != agent.ErrorReasonCoreStopped {
			return fmt.Errorf("operation after Core Stop did not return core_stopped: %w", err)
		}
	}
	if writer.closes.Load() != 1 || waits.Load() != 1 {
		return fmt.Errorf("the Core connection released %d times and waited %d times", writer.closes.Load(), waits.Load())
	}
	return out.Encode(map[string]any{"sessionClosed": true, "coreResourcesReleasedOnce": true, "postStopRejected": true})
}

func admissionMCP(plan admissionPlan, raw json.RawMessage) (*mcp.Server, string, error) {
	var config struct {
		Command, URL string
		Args         []string
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		return nil, "", err
	}
	if plan.Scenario.Parameters.MCPTool != admissionMCPTool {
		return nil, "", errors.New("invalid MCP tool binding")
	}
	if plan.CaseID == "SDK-CASE-046" {
		if plan.Scenario.Parameters.MCPTransport != "stdio" || config.URL != "" || config.Command != "python3" ||
			len(config.Args) != 6 || config.Args[0] != "-u" || config.Args[1] != "-c" ||
			config.Args[3] != "stdio" || !admissionToken(config.Args[4]) {
			return nil, "", errors.New("invalid recorded stdio MCP configuration")
		}
		return &mcp.Server{Name: admissionMCPServer, Transport: mcp.TransportStdio, Command: config.Command, Args: config.Args}, config.Args[4], nil
	}
	endpoint, err := url.Parse(config.URL)
	if err != nil || plan.Scenario.Parameters.MCPTransport != "http" || config.Command != "" || len(config.Args) != 0 ||
		endpoint.Scheme != "http" || endpoint.User != nil || endpoint.Hostname() != "127.0.0.1" ||
		endpoint.Path != "/mcp" || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return nil, "", errors.New("invalid recorded Streamable HTTP MCP configuration")
	}
	_, port, splitErr := net.SplitHostPort(endpoint.Host)
	number, portErr := strconv.ParseUint(port, 10, 16)
	if splitErr != nil || portErr != nil || number == 0 {
		return nil, "", errors.New("invalid recorded MCP loopback port")
	}
	return &mcp.Server{Name: admissionMCPServer, Transport: mcp.TransportHTTP, URL: config.URL}, "", nil
}

type admissionMCPObservation struct{ call, token string }

func (o *admissionMCPObservation) started(payload agent.ToolCallPayload) error {
	if o.call != "" || payload.ToolCallID == "" || payload.Provider != "mcp:"+admissionMCPServer || payload.ToolName != admissionMCPTool {
		return errors.New("unmatched or repeated MCP call")
	}
	o.call = payload.ToolCallID
	return nil
}

func (o *admissionMCPObservation) completed(payload agent.ToolResultPayload) error {
	if o.call == "" || o.call != payload.ToolCallID || payload.Provider != "mcp:"+admissionMCPServer ||
		payload.ToolName != admissionMCPTool || payload.Status != "completed" || payload.RawOutput == nil || o.token != "" {
		return errors.New("missing or unsuccessful matching MCP result")
	}
	raw, err := json.Marshal(*payload.RawOutput)
	if err != nil {
		return err
	}
	var result struct{ Content []struct{ Type, Text string } }
	if err := json.Unmarshal(raw, &result); err != nil {
		return err
	}
	if len(result.Content) == 0 || result.Content[0].Type != "text" || !admissionToken(result.Content[0].Text) {
		return errors.New("missing generated MCP token")
	}
	o.token = result.Content[0].Text
	return nil
}

func admissionToken(token string) bool {
	suffix, ok := strings.CutPrefix(token, "REPLAY_MCP_")
	return ok && len(suffix) == 64 && !strings.ContainsFunc(suffix, func(r rune) bool {
		return !strings.ContainsRune("0123456789abcdef", r)
	})
}
