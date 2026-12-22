package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	agentpi "github.com/zoumo/agent-sdk-go/agent/pi"
	pisim "github.com/zoumo/agent-sdk-go/agent/pi/tests/simulation"
	nativepi "github.com/zoumo/agent-sdk-go/client/pi"
	nativepisim "github.com/zoumo/agent-sdk-go/client/pi/tests/simulation"
	piproof "github.com/zoumo/agent-sdk-go/internal/testsupport/pi/behavior"
	"github.com/zoumo/agent-sdk-go/mcp"
	"github.com/zoumo/agent-sdk-go/processenv"
	"github.com/zoumo/agent-sdk-go/replay"
)

type piAdmissionPlan struct {
	CaseID, Model   string
	PiAdmission     bool
	Args, Prompts   []string
	HistoryBindings []struct {
		Role, SessionID, Source, NativeTarget, SHA256, Project string
	}
	Scenario struct {
		Parameters struct {
			AdditionalSystemPrompt     struct{ Open, Resume string }
			FileContent, MarkerContent *string
			Effort                     string
		}
	}
}

func acceptPiAdmission(ctx context.Context, root, fixtureDir, workspace string, plan piAdmissionPlan) (id string, err error) {
	fixture, err := replay.Open(fixtureDir)
	if err != nil {
		return "", err
	}
	if fixture.AgentType != "pi" || fixture.Tool.Source != replay.ToolSourceEmbedded || fixture.Current == nil {
		return "", errors.New("pi: admission requires a prepared embedded replay")
	}
	code := strings.TrimPrefix(plan.CaseID, "SDK-CASE-")
	want := []string{"main"}
	if code == "044" || code == "045" {
		want = append(want, "probe")
	}
	if !slices.Equal(fixture.Current.Connections, want) {
		return "", errors.New("pi: material declares different connections")
	}
	// Starting an embedded mock rebinds the fixture's workspace and TMPDIR
	// route. The SDK launcher and its handoff files need a stable directory.
	dir, err := os.MkdirTemp(root, "pi-admission-")
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	if err := os.Setenv("TMPDIR", dir); err != nil {
		return "", err
	}
	defer func() {
		data, readErr := os.ReadFile(filepath.Join(dir, "execution"))
		if readErr == nil {
			id = string(data)
			report, reportErr := fixture.ExecutionReport(id)
			err = errors.Join(err, reportErr)
			if reportErr == nil && report.Status != replay.ExecutionStatusPassed {
				err = errors.Join(err, errors.New("pi: replay did not pass all declared connections"))
			}
		} else {
			err = errors.Join(err, readErr)
		}
	}()
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	sessionDir := filepath.Join(dir, "sessions")
	if err := os.Mkdir(sessionDir, 0o700); err != nil {
		return "", err
	}
	peerArgs := []string{"--pi-admission-peer", fixture.FixtureDir, root, dir}
	out, err := os.OpenFile(filepath.Join(root, "deliveries.jsonl"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	if piConfiguredLaunch(plan.CaseID) {
		return "", nativepisim.AcceptLaunchedBase(ctx, root, out, nativepi.Options{
			Command: exe, Args: peerArgs, Cwd: workspace,
		})
	}
	provider, model, _ := strings.Cut(plan.Model, "/")
	if plan.CaseID == "SDK-CASE-065" {
		provider, model, err = piFailureModel(plan)
		if err != nil {
			return "", err
		}
	}
	core := agentpi.New(agentpi.Config{
		Provider:               provider,
		Launch:                 &agentpi.LaunchOptions{Executable: exe, Args: peerArgs, Env: processenv.Declaration{}.WithOverrides("PI_CODING_AGENT_SESSION_DIR=" + sessionDir)},
		DisableContextSampling: true,
	})
	flow := piAdmissionFlow{ctx: ctx, core: core, plan: plan, model: model, root: root, dir: sessionDir, output: json.NewEncoder(out)}
	return "", flow.run(workspace)
}

type piAdmissionFlow struct {
	ctx       context.Context
	core      *agentpi.Core
	plan      piAdmissionPlan
	model     string
	root, dir string
	output    *json.Encoder
}

func (f piAdmissionFlow) run(workspace string) (err error) {
	code := strings.TrimPrefix(f.plan.CaseID, "SDK-CASE-")
	wantPrompts := 1
	if slices.Contains([]string{"005", "043", "044", "045"}, code) {
		wantPrompts = 2
	}
	if len(f.plan.Prompts) != wantPrompts {
		return errors.New("pi: admission input count differs from the case")
	}
	for _, prompt := range f.plan.Prompts {
		if strings.TrimSpace(prompt) == "" {
			return errors.New("pi: admission prompt is empty")
		}
	}
	if _, err := f.core.Start(f.ctx); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.core.Stop(context.WithoutCancel(f.ctx))) }()
	open := agent.OpenOptions{Cwd: workspace, AdditionalSystemPrompt: f.plan.Scenario.Parameters.AdditionalSystemPrompt.Open}
	switch code {
	case "044", "065":
		open.Config.Model = f.model
		open.Config.Effort = piLaunchOption(f.plan.Args, "--thinking")
	case "046":
		open.MCPServers = []mcp.Server{{Name: "fixture", Transport: mcp.TransportStdio, Command: "/bin/false", Args: []string{"replay_token"}}}
	case "047":
		open.MCPServers = []mcp.Server{{Name: "fixture", Transport: mcp.TransportHTTP, URL: "http://127.0.0.1:1/mcp"}}
	}
	approves := piToolApproval(code)
	session, err := f.core.OpenWithOptions(f.ctx, open, agentpi.SessionOptions{ToolApproval: approves})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, session.Close(context.WithoutCancel(f.ctx))) }()
	stream, err := session.Events()
	if err != nil {
		return err
	}
	if code == "031" {
		if err := f.core.Stop(f.ctx); agent.CodeOf(err) != agent.ErrorFailedPrecondition {
			return errors.New("pi: Core.Stop did not reject a live session")
		}
	}
	if code == "005" {
		err = f.sendActive(session, stream)
	} else if code == "065" {
		err = f.runFailureTurn(session, stream)
	} else if approves {
		err = pisim.AssertToolApproval(f.ctx, session, stream, f.output, code, f.plan.Prompts[0], f.plan.Scenario.Parameters.MarkerContent)
	} else {
		err = f.runMain(code, session, stream)
	}
	if err != nil {
		return err
	}
	if code == "065" {
		return f.closeFailure(session, stream)
	}
	if err := f.close(session, stream); err != nil {
		return err
	}
	switch code {
	case "031":
		if _, err := session.StartOrSteer(f.ctx, piInput("unexpected post-close input")); agent.CodeOf(err) != agent.ErrorClosed {
			return errors.New("pi: closed session did not reject another input")
		}
		if err := piproof.Record(f.output, "session-close", "Session.Close completed with stream EOF and rejected further input; the supervised Pi process exited"); err != nil {
			return err
		}
		return f.stop(session.ID(), open)
	case "043":
		return f.checkHistory(session.ID())
	case "044", "045":
		return f.resume(code, session.ID(), open)
	}
	return nil
}

func piInput(text string) agent.Input {
	return agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: text}}}}
}

func piText(content []agent.ContentBlock) string {
	var out strings.Builder
	for _, block := range content {
		if block.Text != nil {
			out.WriteString(block.Text.Text)
		}
	}
	return out.String()
}

func (f piAdmissionFlow) sendActive(session agent.Session, stream agent.EventStream) error {
	if err := piBegin(f.ctx, session, f.plan.Prompts[0]); err != nil {
		return err
	}
	for {
		event, err := stream.Next(f.ctx)
		if err != nil {
			return err
		}
		switch event.Type() {
		case agent.EventAgentMessageChunk:
			if event.SessionID != session.ID() || event.EventID == "" || strings.TrimSpace(piText(event.Payload.(agent.MessageChunk).Content)) == "" {
				continue
			}
			if proofErr := piproof.Record(f.output, "progress-before-send", "observed assistant chunk "+event.EventID); proofErr != nil {
				return proofErr
			}
			receipt, err := session.StartOrSteer(f.ctx, piInput(f.plan.Prompts[1]))
			if receipt.Acceptance.Sent == nil || !*receipt.Acceptance.Sent {
				return errors.Join(errors.New("pi: did not completely send the second input"), err)
			}
			return piproof.Record(f.output, "complete-native-write", "StartOrSteer confirmed sending the complete second input in session "+session.ID())
		case agent.EventSessionError:
			return errors.New("pi: failed before active input was sent")
		}
		if state, ok := event.Payload.(agent.StateUpdatePayload); ok && state.State == agent.StateIdle {
			return errors.New("pi: settled before active input progress")
		}
	}
}

func piBegin(ctx context.Context, session agent.Session, prompt string) error {
	receipt, err := session.StartOrSteer(ctx, piInput(prompt))
	if err != nil {
		return err
	}
	if receipt.Result != agent.InputApplied {
		return errors.New("pi: input did not start new work")
	}
	return nil
}

func (f piAdmissionFlow) close(session agent.Session, stream agent.EventStream) error {
	if err := session.Close(f.ctx); err != nil {
		return err
	}
	if err := session.Wait(f.ctx); err != nil {
		return err
	}
	for {
		_, err := stream.Next(f.ctx)
		if errors.Is(err, io.EOF) {
			return f.output.Encode(map[string]any{"type": "session.closed", "sessionID": session.ID()})
		}
		if err != nil {
			return err
		}
	}
}

func (f piAdmissionFlow) stop(sessionID string, open agent.OpenOptions) error {
	if err := f.core.Stop(f.ctx); err != nil {
		return err
	}
	if err := piproof.Record(f.output, "core-stop", "Core.Stop succeeded after releasing the session-owned Pi process"); err != nil {
		return err
	}
	if err := f.core.Stop(f.ctx); err != nil {
		return err
	}
	// Pi Core has no subprocess of its own; the only process belonged to the closed Session.
	if err := piproof.Record(f.output, "stop-once", "repeated Core.Stop returned the same result; Pi Core owns no separate subprocess"); err != nil {
		return err
	}
	_, startErr := f.core.Start(f.ctx)
	_, openErr := f.core.Open(f.ctx, open)
	_, resumeErr := f.core.Resume(f.ctx, agent.ResumeOptions{SessionID: sessionID, OpenOptions: open})
	for _, err := range []error{startErr, openErr, resumeErr} {
		var failure *agent.Error
		if !errors.As(err, &failure) || failure.Code != agent.ErrorClosed || failure.Reason != agent.ErrorReasonCoreStopped {
			return fmt.Errorf("pi: Core accepted work after Stop or returned the wrong failure: %w", err)
		}
	}
	if err := piproof.Record(f.output, "post-stop-rejection", "Start, Open, and Resume returned the terminal CoreStopped reason"); err != nil {
		return err
	}
	return f.output.Encode(map[string]any{"type": "core.stopped", "repeatStop": true, "startOpenResumeRejected": true})
}

func (f piAdmissionFlow) savedFile(id string) (data []byte, project string, err error) {
	for _, binding := range f.plan.HistoryBindings {
		if binding.Role != "runtime" || binding.SessionID != id {
			continue
		}
		if data != nil || !filepath.IsAbs(binding.Project) || !filepath.IsLocal(binding.Source) ||
			binding.NativeTarget != "config/sessions/admission/"+filepath.Base(binding.NativeTarget) ||
			binding.Source != "history/runtime/"+binding.NativeTarget {
			return nil, "", errors.New("invalid or duplicate Pi saved history binding")
		}
		data, err = os.ReadFile(filepath.Join(f.root, binding.Source))
		if err != nil {
			return nil, "", err
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != binding.SHA256 {
			return nil, "", errors.New("pi: saved history hash differs")
		}
		project = binding.Project
	}
	if data == nil {
		return nil, "", errors.New("pi: material omits the saved session")
	}
	return data, project, nil
}

func (f piAdmissionFlow) stageHistory(id, workspace string) (string, error) {
	data, project, err := f.savedFile(id)
	if err != nil {
		return "", err
	}
	first, entries, found := bytes.Cut(data, []byte("\n"))
	var header map[string]json.RawMessage
	if !found || json.Unmarshal(first, &header) != nil {
		return "", errors.New("invalid Pi saved session header")
	}
	var savedID, savedCwd string
	if json.Unmarshal(header["id"], &savedID) != nil || json.Unmarshal(header["cwd"], &savedCwd) != nil ||
		savedID != id || savedCwd != project {
		return "", errors.New("pi: saved history differs from its bound session")
	}
	if workspace != "" {
		// Resume runs in the fixture workspace. Rebase only the private copy.
		header["cwd"], err = json.Marshal(workspace)
		if err != nil {
			return "", err
		}
		first, err = json.Marshal(header)
		if err != nil {
			return "", err
		}
		project = workspace
	}
	path := filepath.Join(f.dir, "saved.jsonl")
	data = append(append(first, '\n'), entries...)
	return project, os.WriteFile(path, data, 0o600)
}

func (f piAdmissionFlow) checkHistory(id string) error {
	project, err := f.stageHistory(id, "")
	if err != nil {
		return err
	}
	var reader agent.HistoryReader = f.core
	history, err := reader.ReadMainHistory(f.ctx, agent.MainHistoryOptions{SessionID: id, Cwd: project})
	if err != nil {
		return err
	}
	want := []string{f.plan.Prompts[0], "quartz", f.plan.Prompts[1], "indigo"}
	roles := []agent.HistoryRole{agent.HistoryRoleUser, agent.HistoryRoleAssistant, agent.HistoryRoleUser, agent.HistoryRoleAssistant}
	if history.SessionID != id || len(history.Messages) != len(want) {
		return errors.New("pi: main history is missing messages or changed identity")
	}
	for index, message := range history.Messages {
		if message.Role != roles[index] || message.Content.Text == nil || message.Content.Text.Text != want[index] {
			return errors.New("pi: main history differs in order, role or content")
		}
	}
	if err := f.output.Encode(history); err != nil {
		return err
	}
	if err := piproof.Record(f.output, "saved-session", "public history read matched the sealed saved session "+id); err != nil {
		return err
	}
	if err := piproof.Record(f.output, "ordered-messages", "public history returned the two exact user/assistant pairs in order"); err != nil {
		return err
	}
	// The supervised peer rejects another standalone launch, and strict
	// execution accepts only the original main connection.
	return piproof.Record(f.output, "read-only", "read and validated saved history after Session.Close; replay declared a single main connection")
}

func (f piAdmissionFlow) resume(code, id string, open agent.OpenOptions) (err error) {
	if _, err := f.stageHistory(id, open.Cwd); err != nil {
		return err
	}
	open.AdditionalSystemPrompt = f.plan.Scenario.Parameters.AdditionalSystemPrompt.Resume

	session, err := f.core.Resume(f.ctx, agent.ResumeOptions{SessionID: id, OpenOptions: open})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, session.Close(context.WithoutCancel(f.ctx))) }()
	if session.ID() != id {
		return errors.New("pi: Resume returned a different native session")
	}
	if err := piproof.Record(f.output, "same-session", "Resume returned the original native ID "+id); err != nil {
		return err
	}
	stream, err := session.Events()
	if err != nil {
		return err
	}
	reply, err := f.turn(session, stream, f.plan.Prompts[1], nil)
	if err != nil {
		return err
	}
	want, assertion := "marble-river-617", "continuation-result"
	if code == "045" {
		want, assertion = "WILLOW_RESUME_045", "resume-instruction"
	}
	if strings.TrimSpace(reply) != want || strings.Contains(f.plan.Prompts[1], want) {
		return errors.New("pi: resumed turn did not independently use the saved context or appended instruction")
	}
	if err := piproof.Record(f.output, assertion, "resumed turn returned "+want+" without the marker in its user input"); err != nil {
		return err
	}
	return f.close(session, stream)
}

func runPiAdmissionPeer(args []string) (err error) {
	if len(args) < 3 {
		return errors.New("pi: replay peer requires fixture, evidence and execution directories")
	}
	fixture, err := replay.Open(args[0])
	if err != nil {
		return err
	}
	var plan piAdmissionPlan
	if err := readPiExtensionJSON(filepath.Join(args[1], "plan.json"), &plan); err != nil {
		return err
	}
	dir, native := args[2], args[3:]
	execution := filepath.Join(dir, "execution")
	opts := replay.MockAgentOptions{Connection: "main", NativeArgs: []string{"--mode", "rpc"}}
	if index := slices.Index(native, "--session"); index >= 0 {
		if index+1 >= len(native) || native[index+1] != filepath.Join(dir, "sessions", "saved.jsonl") {
			return errors.New("pi: Resume did not select the private saved session")
		}
		opts.Connection = "probe"
		id, err := os.ReadFile(execution)
		if err != nil {
			return err
		}
		opts.ExecutionID = string(id)
	} else if _, err := os.Stat(execution); !errors.Is(err, os.ErrNotExist) {
		return errors.New("pi: attempted an additional native launch")
	}
	out, err := piPeerOutput(plan, native, opts.Connection, os.Stdout)
	if err != nil {
		return err
	}
	ctx := context.Background()
	run, err := fixture.StartMockAgent(ctx, opts, replay.StartMockAgentStreams{Reader: os.Stdin, Writer: out, Stderr: os.Stderr})
	if run != nil {
		defer func() {
			// Abort is idempotent after Wait, and closes the transport if startup
			// fails before the parent receives the execution identity.
			err = errors.Join(err, run.Abort())
		}()
	}
	if err != nil {
		return err
	}
	if opts.Connection == "main" {
		if err := os.WriteFile(execution, []byte(run.Start.ExecutionID), 0o600); err != nil {
			return err
		}
	}
	_, err = run.Wait(ctx)
	return err
}

type piPeerWriter struct {
	io.WriteCloser
	recorded, actual string
}

func (w piPeerWriter) Write(frame []byte) (int, error) {
	// Replay matches the original stream. Project only the reported path of
	// the pinned extension to the SDK-owned launch file for this process.
	projected, err := rebasePiExtensionPath(frame, w.recorded, w.actual)
	if err != nil {
		return 0, err
	}
	n, err := w.WriteCloser.Write(projected)
	if err == nil && n != len(projected) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return 0, err
	}
	return len(frame), nil
}

func rebasePiExtensionPath(frame []byte, recorded, actual string) ([]byte, error) {
	var response struct {
		Type, Command string
		Data          struct {
			Commands []struct {
				Name, Source string
				SourceInfo   struct{ Path string }
			}
		}
	}
	if err := json.Unmarshal(frame, &response); err != nil {
		return nil, err
	}
	if response.Type != "response" || response.Command != "get_commands" {
		return frame, nil
	}
	for _, command := range response.Data.Commands {
		if command.Name != "agent-sdk-session-ready" || command.Source != "extension" || command.SourceInfo.Path != recorded {
			continue
		}
		recordedJSON, err := json.Marshal(recorded)
		if err != nil {
			return nil, err
		}
		actualJSON, err := json.Marshal(actual)
		if err != nil {
			return nil, err
		}
		return bytes.ReplaceAll(frame, recordedJSON, actualJSON), nil
	}
	return nil, errors.New("pi: replay did not report the sealed extension path")
}

func piConfiguredLaunch(caseID string) bool {
	return caseID == "SDK-CASE-021" || caseID == "SDK-CASE-027"
}

func piLaunchOption(args []string, name string) string {
	index := slices.Index(args, name)
	if index < 0 || index+1 >= len(args) {
		return ""
	}
	return args[index+1]
}

func piExtensionDiscoveryDisabled(args []string) bool {
	return slices.Contains(args, "--no-extensions") || slices.Contains(args, "-ne")
}

func piPeerOutput(plan piAdmissionPlan, native []string, connection string, out io.WriteCloser) (io.WriteCloser, error) {
	if piExtensionDiscoveryDisabled(native) {
		return nil, errors.New("pi: SDK disabled automatic extension discovery")
	}
	if plan.CaseID == "SDK-CASE-065" {
		provider, model, err := piFailureModel(plan)
		if err != nil {
			return nil, err
		}
		if piLaunchOption(native, "--mode") != "rpc" || piLaunchOption(native, "--provider") != provider ||
			piLaunchOption(native, "--model") != model {
			return nil, errors.New("pi: SDK launch model differs from the frozen failure selection")
		}
	}
	if piConfiguredLaunch(plan.CaseID) || plan.CaseID == "SDK-CASE-044" {
		effort := plan.Scenario.Parameters.Effort
		if plan.CaseID == "SDK-CASE-044" {
			effort = piLaunchOption(plan.Args, "--thinking")
		}
		provider := piLaunchOption(native, "--provider")
		model := piLaunchOption(native, "--model")
		if piLaunchOption(native, "--mode") != "rpc" || provider == "" || model == "" || provider+"/"+model != plan.Model ||
			piLaunchOption(native, "--thinking") != effort {
			return nil, errors.New("pi: SDK launch model or effort differs from the frozen selection")
		}
	}
	if plan.CaseID == "SDK-CASE-045" {
		prompt := plan.Scenario.Parameters.AdditionalSystemPrompt.Open
		if connection == "probe" {
			prompt = plan.Scenario.Parameters.AdditionalSystemPrompt.Resume
		}
		index := slices.Index(native, "--append-system-prompt")
		if index < 0 || index+1 >= len(native) || prompt == "" {
			return nil, errors.New("pi: SDK omitted the appended instruction")
		}
		value, err := os.ReadFile(native[index+1])
		if err != nil || string(value) != prompt {
			return nil, errors.New("pi: SDK did not send the phase-specific appended instruction")
		}
	}
	code := strings.TrimPrefix(plan.CaseID, "SDK-CASE-")
	approves := piToolApproval(code)
	if !approves && code != "046" && code != "047" {
		return out, nil
	}
	index := slices.Index(native, "-e")
	if index < 0 || index+1 >= len(native) || len(plan.Args) == 0 {
		return nil, errors.New("pi: SDK did not load its configured session extension")
	}
	actual := native[index+1]
	var recorded string
	for index, arg := range plan.Args[:len(plan.Args)-1] {
		if arg == "-e" && filepath.Base(plan.Args[index+1]) == "session.ts" {
			if recorded != "" {
				return nil, errors.New("pi: replay has more than one recorded session extension")
			}
			recorded = plan.Args[index+1]
		}
	}
	if !filepath.IsAbs(recorded) || filepath.Base(recorded) != "session.ts" || !filepath.IsAbs(actual) {
		return nil, errors.New("pi: replay extension path binding is invalid")
	}
	var config struct {
		ToolApproval bool
		MCPServers   []struct {
			Name   string
			Config struct {
				Type, Command, URL string
				Args               []string
			}
		}
	}
	if err := readPiExtensionJSON(filepath.Join(filepath.Dir(actual), "session.json"), &config); err != nil {
		return nil, err
	}
	if approves && !config.ToolApproval {
		return nil, errors.New("pi: SDK did not enable ToolApproval")
	}
	if !approves {
		if len(config.MCPServers) != 1 || config.MCPServers[0].Name != "fixture" ||
			!slices.Contains(native, "builtin:mcp") {
			return nil, errors.New("pi: SDK did not configure the external MCP tool")
		}
		transport := config.MCPServers[0].Config
		if (code == "046" && (transport.Type != "stdio" || transport.Command != "/bin/false" || !slices.Equal(transport.Args, []string{"replay_token"}))) ||
			(code == "047" && (transport.Type != "http" || transport.URL != "http://127.0.0.1:1/mcp")) {
			return nil, errors.New("pi: SDK MCP transport differs from the selected case")
		}
	}
	return piPeerWriter{WriteCloser: out, recorded: recorded, actual: actual}, nil
}

func piToolApproval(code string) bool {
	return code == "008" || code == "009" || code == "010" || code == "011"
}
