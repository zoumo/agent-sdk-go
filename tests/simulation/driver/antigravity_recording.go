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
		Result *struct {
			StopReason string `json:"stopReason"`
		} `json:"result"`
		Error json.RawMessage `json:"error"`
	} `json:"wire"`
}

func assertAntigravityPromptCompletions(root string, want int) error {
	file, err := os.Open(filepath.Join(root, "raw", "raw.jsonl"))
	if err != nil {
		return err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), 32<<20)
	prompts := map[string]bool{}
	terminals := map[string]bool{}
	successes := 0
	for scanner.Scan() {
		var frame antigravityRecordingFrame
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
			return fmt.Errorf("antigravity: decode recorded frame: %w", err)
		}
		id := string(bytes.TrimSpace(frame.Wire.ID))
		if id == "" || id == "null" {
			continue
		}
		switch {
		case frame.Direction == "c2s" && frame.Wire.Method == "session/prompt":
			prompts[id] = true
		case frame.Direction != "s2c" || !prompts[id]:
			continue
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
	}
	if err := scanner.Err(); err != nil {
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
