package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/antigravity"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/mocktest"
)

func acceptAntigravity(ctx context.Context, root string, mock *mocktest.Session, out io.Writer) (err error) {
	plan, err := readAntigravityPlan(root)
	if err != nil {
		return err
	}
	coreConfig, err := plan.coreConfig(plan.transportLimits())
	if err != nil {
		return err
	}
	if plan.CaseID == "SDK-CASE-040" {
		return acceptAntigravityChildMCP(ctx, mock, plan, root, out)
	}
	if plan.CaseID == "antigravity-async-command" {
		return acceptAntigravityAsync(ctx, mock, plan.Project, out)
	}
	want := map[string][]string{
		"SDK-CASE-008": {""},
		"SDK-CASE-009": {""},
		"SDK-CASE-001": {"Ready", "Done", "ACP-REPLAY-ORCHID"},
		"SDK-CASE-012": {""},
		"SDK-CASE-013": {"Green"},
		"SDK-CASE-030": {"", "AFTER_CANCEL_OK"},
		"SDK-CASE-043": {"quartz", "indigo"},
		"SDK-CASE-044": {"Ready", "marble-river-617"},
		"SDK-CASE-045": {"CEDAR_OPEN_045", "WILLOW_RESUME_045"},
	}[plan.CaseID]
	mcpScenario := antigravityMCPScenario(plan.CaseID)
	if mcpScenario != nil {
		want = mcpScenario.expectedText()
	}
	modelResults := antigravityModelResults(plan.CaseID)
	if len(modelResults) != 0 {
		want = modelResults
	}
	workflow, hasWorkflow := antigravityWorkflows[plan.CaseID]
	if !hasWorkflow && len(want) == 0 {
		want, err = plan.Scenario.expectedTurns(plan.CaseID)
		if err != nil {
			return err
		}
	}
	promptCount := len(want)
	if hasWorkflow {
		promptCount = workflow.promptCount
	}
	if promptCount == 0 || len(plan.Prompts) != promptCount || plan.Model == "" || !filepath.IsAbs(plan.Project) {
		return errors.New("invalid Antigravity replay plan")
	}

	openConfig, err := plan.openConfig()
	if err != nil {
		return err
	}
	connection := "main"
	var executionID string
	var factoryErr error
	var run *mocktest.Run
	var client *native.Client
	factoryCalls := 0
	limits := plan.transportLimits()
	if hasWorkflow {
		limits.MaxPendingFrames = workflow.maxPendingFrames
	}
	coreConfig.Limits = limits
	coreConfig.ClientFactory = func(ctx context.Context, options native.ProcessOptions) (*native.Client, error) {
		factoryCalls++
		var err error
		run, err = mock.NewRun(ctx, mocktest.RunOptions{Connection: connection, ExecutionID: executionID})
		if err != nil {
			factoryErr = err
			return nil, err
		}
		executionID = run.Start.ExecutionID
		input := run.Writer
		if connection == "probe" && plan.CaseID == "SDK-CASE-043" {
			input = antigravityHistoryReplayInput{
				WriteCloser: run.Writer,
				consumed:    run.FullConsumption(),
				done:        run.Done(),
				canceled:    ctx.Done(),
			}
		}
		client, err = native.Attach(input, run.Reader, options.ConnectionOptions)
		return client, err
	}
	core := antigravity.New(coreConfig)
	if _, err := core.Start(ctx); err != nil {
		return err
	}
	stopChecked := false
	defer func() {
		if !stopChecked {
			err = errors.Join(err, core.Stop(context.WithoutCancel(ctx)))
		}
	}()

	opts := agent.OpenOptions{
		Cwd: plan.Project, Config: openConfig,
		PermissionPreset: agent.PermissionPresetManualReview,
	}
	if mcpScenario != nil {
		opts.MCPServers, err = mcpScenario.servers(plan.Project, root)
		if err != nil {
			return err
		}
	}
	instructions := plan.Scenario.Parameters.AdditionalSystemPrompt
	if plan.CaseID == "SDK-CASE-044" && strings.Contains(plan.Prompts[1], want[1]) {
		return errors.New("antigravity: resume prompt discloses the saved marker")
	}
	if plan.CaseID == "SDK-CASE-045" {
		if strings.Contains(plan.Prompts[0], want[0]) || strings.Contains(plan.Prompts[1], want[0]) ||
			strings.Contains(plan.Prompts[1], want[1]) {
			return errors.New("antigravity: prompt discloses a system instruction marker")
		}
		if instructions.Open == "" || instructions.Resume == "" || instructions.Open == instructions.Resume {
			return errors.New("antigravity: expected distinct Open and Resume instructions")
		}
		opts.AdditionalSystemPrompt = instructions.Open
	}
	session, err := core.Open(ctx, opts)
	if err != nil {
		return finishAntigravityRun(ctx, run, nil, errors.Join(err, factoryErr))
	}
	var resumeID string
	defer func() {
		if session != nil {
			err = finishAntigravityRun(ctx, run, session, err)
		}
	}()
	stream, err := session.Events()
	if err != nil {
		return err
	}
	if hasWorkflow {
		return workflow.run(ctx, antigravityWorkflow{
			session: session, stream: stream, client: client, prompts: plan.Prompts,
			project: plan.Project, files: plan.Scenario.Files, root: root, out: out,
			commandMarker: plan.Scenario.Parameters.MarkerContent,
			close: func() error {
				err := finishAntigravityRun(ctx, run, session, nil)
				session = nil
				return err
			},
			stop: func(id string) error {
				before := factoryCalls
				if err := assertAntigravityCoreStop(context.WithoutCancel(ctx), core, opts, id); err != nil {
					return err
				}
				if factoryCalls != before {
					return errors.New("antigravity: stopped Core attached another native client")
				}
				stopChecked = true
				return nil
			},
		})
	}
	if len(modelResults) != 0 {
		return antigravityConfigTurns(ctx, plan, session, stream, out, root, modelResults)
	}
	if mcpScenario != nil {
		return mcpScenario.run(ctx, session, stream, out, root, plan.Prompts)
	}
	if plan.CaseID == "SDK-CASE-012" {
		if err := antigravityHeldFileApprovalTurn(ctx, session, stream, out, plan.Project, plan.Prompts[0]); err != nil {
			return err
		}
		return writeAntigravityChecks(out, "pending-event", "pending-control", "completion")
	}
	for index, expected := range want {
		resume := (plan.CaseID == "SDK-CASE-001" && index == 2) ||
			((plan.CaseID == "SDK-CASE-044" || plan.CaseID == "SDK-CASE-045") && index == 1)
		if resume {
			resumeID = session.ID()
			err := finishAntigravityRun(ctx, run, session, nil)
			session = nil
			if err != nil {
				return err
			}
			connection, run, factoryErr = "probe", nil, nil
			opts.AdditionalSystemPrompt = instructions.Resume
			if plan.CaseID == "SDK-CASE-044" {
				opts.Config.Effort = plan.ReasoningEffort
			}
			session, err = core.Resume(ctx, agent.ResumeOptions{SessionID: resumeID, OpenOptions: opts})
			if err != nil {
				return finishAntigravityRun(ctx, run, nil, errors.Join(err, factoryErr))
			}
			if session.ID() != resumeID {
				return errors.New("antigravity: resume changed the ACP session identity")
			}
			stream, err = session.Events()
			if err != nil {
				return err
			}
		}
		caseID := plan.CaseID
		if caseID == "SDK-CASE-030" && index != 0 {
			caseID = ""
		}
		if err := antigravityTurn(ctx, session, stream, out, caseID, plan.Project, plan.Prompts[index], expected, plan.Scenario, nil, root); err != nil {
			return err
		}
		if err := observeAntigravityTurn(out, caseID, index); err != nil {
			return err
		}
	}
	if plan.CaseID == "SDK-CASE-043" {
		id := session.ID()
		err := finishAntigravityRun(ctx, run, session, nil)
		session = nil
		if err != nil {
			return err
		}
		connection, run, factoryErr = "probe", nil, nil
		history, readErr := core.ReadMainHistory(ctx, agent.MainHistoryOptions{SessionID: id, Cwd: plan.Project})
		// ReadMainHistory owns and has already closed the probe client.
		if err := finishAntigravityHistory(ctx, run, errors.Join(readErr, factoryErr)); err != nil {
			return err
		}
		if err := assertAntigravityMainHistory(history, id, plan.Prompts, want, out); err != nil {
			return err
		}
		return writeAntigravityChecks(out, "saved-session", "ordered-messages", "read-only")
	}
	return nil
}

func readAntigravityPlan(root string) (antigravityPlan, error) {
	var plan antigravityPlan
	data, err := os.ReadFile(filepath.Join(root, "plan.json"))
	if err != nil {
		return plan, err
	}
	if err := json.Unmarshal(data, &plan); err != nil {
		return plan, err
	}
	return plan, nil
}

func observeAntigravityTurn(out io.Writer, caseID string, turn int) error {
	switch caseID {
	case "SDK-CASE-001":
		switch turn {
		case 0:
			return writeAntigravityChecks(out, "first-result")
		case 1:
			return writeAntigravityChecks(out, "second-result")
		}
	case "SDK-CASE-002", "SDK-CASE-003":
		return writeAntigravityChecks(out, "native-content", "content-result")
	case "SDK-CASE-004":
		return writeAntigravityChecks(out, "blocks", "text-instruction", "attachment-results")
	case "SDK-CASE-013", "SDK-CASE-014":
		return writeAntigravityChecks(out, "native-question", "answer", "result")
	case "SDK-CASE-015":
		return writeAntigravityChecks(out, "question", "answer", "result")
	case "SDK-CASE-008", "SDK-CASE-009":
		return writeAntigravityChecks(out, "request", "decision", "side-effect")
	case "SDK-CASE-030":
		return writeAntigravityChecks(out, "progress", "interrupt")
	case "SDK-CASE-044":
		if turn == 1 {
			return writeAntigravityChecks(out, "same-session", "continuation-result")
		}
	case "SDK-CASE-045":
		if turn == 0 {
			return writeAntigravityChecks(out, "open-instruction")
		}
		return writeAntigravityChecks(out, "same-session", "resume-instruction")
	case "SDK-CASE-052":
		return writeAntigravityChecks(out, "native-content", "content-result", "audio-scope")
	case "SDK-CASE-063", "SDK-CASE-064":
		return writeAntigravityChecks(out, "native-content", "content-result")
	}
	return nil
}

func finishAntigravityRun(ctx context.Context, run *mocktest.Run, session agent.Session, cause error) error {
	if run == nil {
		return cause
	}
	var closed error
	if session != nil {
		if cause == nil {
			select {
			case <-run.FullConsumption():
			case <-run.Done():
			case <-ctx.Done():
				cause = ctx.Err()
			}
		}
		closed = session.Close(context.WithoutCancel(ctx))
	} else {
		closed = run.CloseSDK()
	}
	if cause != nil {
		closed = errors.Join(closed, run.Abort())
	}
	_, err := run.Wait(ctx)
	return errors.Join(cause, closed, err)
}

const cancelledStopReason = "cancelled" //nolint:misspell // ACP stop-reason spelling.

func startAntigravityTurn(ctx context.Context, session agent.Session, input agent.Input) error {
	receipt, err := session.StartOrSteer(ctx, input)
	if err != nil {
		return err
	}
	if receipt.Result != agent.InputApplied || receipt.Acceptance.Sent == nil || !*receipt.Acceptance.Sent {
		return errors.New("antigravity: did not send the prompt")
	}
	return nil
}

func antigravityTurn(
	ctx context.Context, session agent.Session, stream agent.EventStream, out io.Writer, caseID, project, prompt, expected string,
	scenario antigravityContentAndForms, onProgress func() error, root string,
) error {
	input := antigravityInput(prompt)
	if scenario.Parameters.Media.MIMEType != "" {
		if strings.Contains(prompt, expected) {
			return errors.New("antigravity: media prompt discloses the expected content")
		}
		capability := agent.CapabilityPromptResource
		if caseID == "SDK-CASE-052" {
			capability = agent.CapabilityPromptAudio
		}
		if !session.Capabilities().Supports(capability) {
			return fmt.Errorf("antigravity: Session did not report capability %s", capability)
		}
	}
	input.Content = append(input.Content, scenario.Parameters.Attachments...)
	if err := startAntigravityTurn(ctx, session, input); err != nil {
		return err
	}
	var text strings.Builder
	progressObserved := false
	answered, interrupted := false, false
	toolStatus := ""
	fileApproval := newAntigravityFileApproval(caseID, project)
	for {
		event, err := stream.Next(ctx)
		if err != nil {
			return err
		}
		if event.SessionID != session.ID() {
			return errors.New("antigravity: event has the wrong session identity")
		}
		if err := fileApproval.observe(event.Payload); err != nil {
			return err
		}
		if caseID == "SDK-CASE-044" || caseID == "SDK-CASE-030" {
			if err := json.NewEncoder(out).Encode(event); err != nil {
				return err
			}
		}
		switch payload := event.Payload.(type) {
		case agent.MessageChunk:
			for _, block := range payload.Content {
				if block.Text != nil {
					text.WriteString(block.Text.Text)
				}
			}
			if onProgress != nil && !progressObserved && strings.TrimSpace(text.String()) != "" {
				progressObserved = true
				if err := onProgress(); err != nil {
					return err
				}
			}
			if caseID == "SDK-CASE-030" && !interrupted && text.Len() != 0 {
				result, err := session.Interrupt(ctx, agent.InterruptOptions{})
				if err != nil {
					return err
				}
				if result.Result != agent.InterruptAcknowledged {
					return errors.New("antigravity: did not acknowledge active work cancellation")
				}
				interrupted = true
			}
		case agent.InteractionRequestedPayload:
			if answered {
				return errors.New("antigravity: requested another interaction")
			}
			if fileApproval != nil {
				if err := fileApproval.answer(ctx, session, payload); err != nil {
					return err
				}
			} else if err := answerAntigravity(ctx, session, caseID, payload, scenario.Answers.Form); err != nil {
				return err
			}
			answered = true
			if len(scenario.Answers.Form) != 0 {
				text.Reset()
			}
		case agent.ToolCallPayload:
			if len(scenario.Parameters.Attachments) != 0 {
				return errors.New("antigravity: structured input used a tool")
			}
		case agent.ToolResultPayload:
			toolStatus = payload.Status
		case agent.StateUpdatePayload:
			if payload.State != agent.StateIdle {
				continue
			}
			if payload.Error != nil {
				return errors.New("antigravity: prompt failed")
			}
			switch caseID {
			case "SDK-CASE-030":
				if payload.StopReason != cancelledStopReason || !interrupted || strings.Contains(text.String(), "20.") {
					return errors.New("antigravity: prompt did not stop during streaming")
				}
			case "SDK-CASE-024":
				if err := checkAntigravityActiveModelTurn(payload.StopReason, text.String(), expected, progressObserved); err != nil {
					return err
				}
			default:
				actual := strings.TrimSpace(text.String())
				if onProgress == nil && len(antigravityModelResults(caseID)) != 0 && (expected == "Ready" || expected == "Done") {
					actual = strings.TrimSuffix(actual, ".")
				}
				if caseID == "SDK-CASE-044" && expected == "Ready" {
					actual = strings.TrimSuffix(actual, ".")
				}
				if caseID == "SDK-CASE-001" {
					if expected == "ACP-REPLAY-ORCHID" {
						parts := strings.Fields(actual)
						if len(parts) != 0 {
							actual = parts[len(parts)-1]
						}
					} else {
						actual = strings.TrimSuffix(actual, ".")
					}
				}
				if payload.StopReason != "end_turn" || (expected != "" && actual != expected) {
					return fmt.Errorf("unexpected Antigravity result %q (%s)", text.String(), payload.StopReason)
				}
			}
			switch caseID {
			case "SDK-CASE-013", "SDK-CASE-014", "SDK-CASE-015":
				if !answered {
					return errors.New("antigravity: form was not answered")
				}
			}
			if err := fileApproval.complete(root, out); err != nil {
				return err
			}
			return json.NewEncoder(out).Encode(map[string]any{
				"sessionId": session.ID(), "text": text.String(),
				"stopReason": payload.StopReason, "answered": answered, "interrupted": interrupted, "toolStatus": toolStatus,
			})
		}
	}
}

func answerAntigravity(ctx context.Context, session agent.Session, caseID string, payload agent.InteractionRequestedPayload, formAnswers []string) error {
	var answer agent.Answer
	switch {
	case !payload.Blocking:
		return errors.New("antigravity: interaction must be blocking")
	case (antigravityPermissionCase(caseID) || caseID == "SDK-CASE-006") && payload.Request.Kind == agent.InteractionPermission:
		kind := agent.PermissionReject
		if caseID == "SDK-CASE-009" || caseID == "SDK-CASE-010" || caseID == "SDK-CASE-012" || caseID == "SDK-CASE-006" {
			kind = agent.PermissionAllow
		}
		for _, option := range payload.Request.Options {
			if option.Kind == kind && option.Scope == agent.PermissionScopeOnce {
				answer = agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: option.OptionID}
				break
			}
		}
	case caseID == "SDK-CASE-013" && payload.Request.Kind == agent.InteractionForm:
		properties, _ := payload.Request.RequestedSchema["properties"].(map[string]any)
		question, _ := properties["q1"].(map[string]any)
		options, _ := question["oneOf"].([]any)
		for _, raw := range options {
			option, _ := raw.(map[string]any)
			if option["title"] == "Green" {
				answer = agent.FormAnswer{Outcome: agent.FormAccept, Content: map[string]any{"q1": option["const"]}}
				break
			}
		}
	case len(formAnswers) != 0 && payload.Request.Kind == agent.InteractionForm:
		var err error
		answer, err = antigravityFreeTextAnswer(payload.Request.RequestedSchema, formAnswers)
		if err != nil {
			return err
		}
	}
	if answer == nil {
		return errors.New("antigravity: did not offer the expected interaction")
	}
	receipt, err := session.Answer(ctx, payload.Interaction, answer)
	if err != nil {
		return err
	}
	if receipt.Acceptance.Sent == nil || !*receipt.Acceptance.Sent {
		return errors.New("antigravity: did not send the interaction answer")
	}
	return nil
}
