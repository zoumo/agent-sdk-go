package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type antigravityRecordingFrame struct {
	Direction string `json:"direction"`
	Wire      struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		Result *struct {
			StopReason string `json:"stopReason"`
			Outcome    *struct {
				Kind     string `json:"outcome"`
				OptionID string `json:"optionId"`
			} `json:"outcome"`
		} `json:"result"`
		Error json.RawMessage `json:"error"`
	} `json:"wire"`
}

func readAntigravityRecording(root string, visit func(antigravityRecordingFrame) error) error {
	file, err := os.Open(filepath.Join(root, "raw", "raw.jsonl"))
	if err != nil {
		return err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), 32<<20)
	for scanner.Scan() {
		var frame antigravityRecordingFrame
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
			return fmt.Errorf("antigravity: decode recorded frame: %w", err)
		}
		if err := visit(frame); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func assertAntigravityPromptCompletions(root string, want int) error {
	prompts := map[string]bool{}
	terminals := map[string]bool{}
	successes := 0
	err := readAntigravityRecording(root, func(frame antigravityRecordingFrame) error {
		id := string(bytes.TrimSpace(frame.Wire.ID))
		if id == "" || id == "null" {
			return nil
		}
		switch {
		case frame.Direction == "c2s" && frame.Wire.Method == "session/prompt":
			prompts[id] = true
		case frame.Direction != "s2c" || !prompts[id]:
			return nil
		case frame.Wire.Result != nil && frame.Wire.Result.StopReason != "":
			if terminals[id] {
				return errors.New("antigravity: prompt received duplicate terminal responses")
			}
			terminals[id] = true
			successes++
		case len(frame.Wire.Error) != 0 && string(frame.Wire.Error) != "null":
			if terminals[id] {
				return errors.New("antigravity: prompt received duplicate terminal responses")
			}
			terminals[id] = true
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(prompts) != want || len(terminals) != want || successes == 0 {
		return fmt.Errorf(
			"antigravity: recorded %d prompt requests and %d terminal responses, want %d with success",
			len(prompts), len(terminals), want,
		)
	}
	return nil
}

func recordedAntigravityApproval(root, toolCallID, optionID string) (json.RawMessage, error) {
	var requestID json.RawMessage
	answered := false
	err := readAntigravityRecording(root, func(frame antigravityRecordingFrame) error {
		if frame.Direction == "s2c" && frame.Wire.Method == "session/request_permission" {
			var params struct {
				ToolCall struct {
					ID string `json:"toolCallId"`
				} `json:"toolCall"`
			}
			if err := json.Unmarshal(frame.Wire.Params, &params); err != nil {
				return err
			}
			if params.ToolCall.ID == toolCallID {
				if requestID != nil || !antigravityRPCID(frame.Wire.ID) {
					return errors.New("antigravity: invalid or duplicate recorded permission request")
				}
				requestID = frame.Wire.ID
			}
		}
		if frame.Direction == "c2s" && frame.Wire.Method == "" && requestID != nil &&
			bytes.Equal(requestID, frame.Wire.ID) && frame.Wire.Result != nil {
			outcome := frame.Wire.Result.Outcome
			answered = outcome != nil && outcome.Kind == "selected" && outcome.OptionID == optionID
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !answered {
		return nil, errors.New("antigravity: recorded permission answer did not match the tool call and selected option")
	}
	return requestID, nil
}

func assertAntigravityFileDiff(root, toolCallID, filePath, contents string) error {
	found := false
	err := readAntigravityRecording(root, func(frame antigravityRecordingFrame) error {
		if frame.Direction != "s2c" || frame.Wire.Method != "session/update" {
			return nil
		}
		var params struct {
			Update struct {
				ToolCallID string          `json:"toolCallId"`
				Status     string          `json:"status"`
				Content    json.RawMessage `json:"content"`
			} `json:"update"`
		}
		if err := json.Unmarshal(frame.Wire.Params, &params); err != nil {
			return err
		}
		if params.Update.ToolCallID != toolCallID || params.Update.Status != "completed" {
			return nil
		}
		var blocks []struct {
			Type    string `json:"type"`
			Path    string `json:"path"`
			NewText string `json:"newText"`
		}
		if err := json.Unmarshal(params.Update.Content, &blocks); err != nil {
			return err
		}
		for _, block := range blocks {
			if block.Type == "diff" && block.Path == filePath && block.NewText == contents {
				found = true
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !found {
		return errors.New("antigravity: completed file write missing the expected diff")
	}
	return nil
}
