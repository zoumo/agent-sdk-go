package agentclaude

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/claude"
)

const claudeStopTaskVersion = "2.1.341"

type claudeTaskFrame struct {
	ID          string `json:"task_id"`
	Run         string `json:"run_id"`
	Tool        string `json:"tool_use_id"`
	Kind        string `json:"task_type"`
	Description string `json:"description"`
	Status      string `json:"status"`
	Background  *bool  `json:"is_backgrounded"`
}

type claudeTask struct {
	claudeTaskFrame
	toolName string
	phase    claudeTaskPhase
	reused   bool
}

type claudeTaskPhase uint8

const (
	_ claudeTaskPhase = iota // No background declaration yet.
	taskBackground
	taskUnlisted
	taskTerminal
)

type claudeTaskRun struct{ id, run string }

type claudeCancelTarget struct {
	TaskID string `json:"taskId"`
	RunID  string `json:"runId"`
}

func (s *session) backgroundEvent(received claude.Received) ([]agent.Event, error) {
	e := received.Event
	if e.SessionID != s.id || received.Origin != "live" {
		return nil, nil
	}
	if e.System == nil {
		return s.unsupportedNativeEvent(received, e.Type, e.Subtype, map[string]any{}), nil
	}
	var frames []claudeTaskFrame
	present := make(map[string]bool)
	snapshot := e.Subtype == "background_tasks_changed"
	if snapshot {
		if e.System.Tasks == nil {
			return nil, nil
		}
		for _, raw := range e.System.Tasks {
			var item claudeTaskFrame
			if json.Unmarshal(raw, &item) != nil || item.ID == "" || present[item.ID] {
				return s.gap(received, "native_background_list_invalid", "Claude background list has an invalid task identity", nil)
			}
			present[item.ID] = true
			frames = append(frames, item)
		}
	} else {
		n := e.System
		item := claudeTaskFrame{
			ID: n.TaskID, Kind: valueOf(n.TaskType), Run: valueOf(n.RunID),
			Tool: valueOf(n.ToolUseID), Description: n.Description,
			Status: n.Status, Background: n.IsBackgrounded,
		}
		if item.ID == "" {
			return s.unsupportedNativeEvent(received, e.Type, e.Subtype, map[string]any{}), nil
		}
		if e.Subtype == "task_updated" && len(n.Patch) != 0 {
			if err := json.Unmarshal(n.Patch, &item); err != nil || item.ID != n.TaskID ||
				item.Run != valueOf(n.RunID) || item.Tool != valueOf(n.ToolUseID) {
				return s.gap(received, "native_task_patch_invalid", "Claude task patch has invalid fields", nil)
			}
		}
		frames = append(frames, item)
	}

	var events []agent.Event
	for _, frame := range frames {
		switch frame.Kind {
		case "", "local_bash", "local_agent", "local_workflow":
			continue
		}
		events = s.unsupportedNativeEvent(received, e.Type, e.Subtype, map[string]any{})
		break
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, nil
	}
	for _, frame := range frames {
		if err := s.observeTaskLocked(frame, snapshot, e.Subtype == "task_started"); err != nil {
			s.mu.Unlock()
			return nil, err
		}
	}
	if snapshot {
		for id, task := range s.tasks {
			if task.phase == taskBackground && !present[id] {
				task.phase = taskUnlisted
				s.tasks[id] = task
			}
		}
	}
	payload, err := s.publishableBackgroundLocked()
	s.mu.Unlock()
	if payload == nil || err != nil {
		return events, err
	}
	event, err := s.newEvent(received, "", *payload, nativeEventTime(received.Raw), nil)
	if err != nil {
		return nil, err
	}
	return append(events, event), nil
}

func (s *session) observeTaskLocked(frame claudeTaskFrame, snapshot, started bool) error {
	current, known := s.tasks[frame.ID]
	if s.retiredTaskRuns[claudeTaskRun{frame.ID, frame.Run}] {
		return nil
	}
	if known && frame.Run != "" && current.Run != "" && current.Run != frame.Run {
		// Only a start or full list can establish a replacement run.
		if !snapshot && (!started || (current.phase != taskTerminal && current.phase != taskUnlisted)) {
			return nil
		}
		if s.retiredTaskRuns == nil {
			s.retiredTaskRuns = make(map[claudeTaskRun]bool)
		}
		s.retiredTaskRuns[claudeTaskRun{frame.ID, current.Run}] = true
		current = claudeTask{reused: true}
	} else if current.phase == taskTerminal ||
		(current.Tool != "" && frame.Tool != "" && current.Tool != frame.Tool) ||
		(current.reused && frame.Run == "" && (frame.Tool == "" || frame.Tool != current.Tool)) {
		return nil
	}
	if !known && !snapshot && !started && !terminalTask(frame.Status) && frame.Background == nil {
		return nil
	}
	if len(s.tasks)+len(s.retiredTaskRuns) >= maxClaudeLiveState && (!known || current.ID == "") {
		return adapterError(agent.ErrorResourceExhausted, "native_task_capacity", "Claude task tracking exceeded its limit", nil)
	}
	current.ID = frame.ID
	if frame.Run != "" {
		current.Run = frame.Run
	}
	if frame.Tool != "" {
		current.Tool = frame.Tool
		if call, ok := s.toolCall(toolItemID("", frame.Tool)); ok {
			current.toolName = call.identity.toolName
		}
	}
	if frame.Kind != "" {
		current.Kind = frame.Kind
	}
	if frame.Description != "" {
		current.Description = frame.Description
	}
	switch {
	case terminalTask(frame.Status):
		current.phase = taskTerminal
	case snapshot:
		current.phase = taskBackground
	case frame.Background != nil && (!started || current.phase != taskUnlisted):
		if *frame.Background {
			current.phase = taskBackground
		} else if !started {
			current.phase = taskUnlisted
		}
	}
	if s.tasks == nil {
		s.tasks = make(map[string]claudeTask)
	}
	s.tasks[frame.ID] = current
	return nil
}

func terminalTask(status string) bool {
	switch status {
	case "completed", "failed", "stopped", "killed":
		return true
	default:
		return false
	}
}

func (s *session) publishableBackgroundLocked() (*agent.StateUpdatePayload, error) {
	items := make([]agent.BackgroundWork, 0)
	for _, task := range s.tasks {
		if task.phase != taskBackground {
			continue
		}
		item := agent.BackgroundWork{Title: task.Description}
		if strings.TrimSpace(item.Title) == "" {
			item.Title = task.Kind
		}
		switch task.Kind {
		case "local_bash":
			item.Type, item.TerminalID = agent.BackgroundTerminal, task.ID
		case "local_agent":
			item.Type, item.SessionID = agent.BackgroundSubagent, task.ID
		case "local_workflow":
			if task.Tool == "" {
				continue
			}
			item.Type, item.ToolCallID = agent.BackgroundToolCall, task.Tool
		default:
			continue
		}
		isBash := task.Kind == "local_bash" && task.toolName == "Bash"
		isAgent := task.Kind == "local_agent" && (task.toolName == "Agent" || task.toolName == "Task")
		if s.stopTaskVersion == claudeStopTaskVersion && task.Run != "" && (isBash || isAgent) {
			raw, err := json.Marshal(claudeCancelTarget{TaskID: task.ID, RunID: task.Run})
			if err != nil {
				return nil, err
			}
			item.Cancel, err = agent.NewBackgroundCancel(raw)
			if err != nil {
				return nil, err
			}
		}
		items = append(items, item)
	}
	return s.background.Update(s.background.Revision(), s.foregroundStateLocked(), items)
}

func (s *session) CancelBackground(ctx context.Context, cancel *agent.BackgroundCancel) error {
	s.mu.Lock()
	native, err := s.background.Resolve(cancel)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	var target claudeCancelTarget
	if err := native.Decode(&target); err != nil {
		return err
	}
	err = s.native.StopTask(ctx, target.TaskID, func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		_, err := s.background.Resolve(cancel)
		return err
	})
	return nativeOperationError("stop_task", err)
}

func valueOf(str *string) string {
	if str == nil {
		return ""
	}
	return *str
}

func isBackgroundTaskEvent(subtype string) bool {
	switch subtype {
	case "background_tasks_changed", "task_started", "task_updated", "task_notification":
		return true
	default:
		return false
	}
}
