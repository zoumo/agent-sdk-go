package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/zoumo/agent-sdk-go/replay"
)

func main() {
	if err := checkReplay(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func checkReplay(tag, sum string) error {
	root, err := os.MkdirTemp(".", "fixture-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	root, err = filepath.Abs(root)
	if err != nil {
		return err
	}
	fixture, err := replay.Prepare(replay.PrepareOptions{
		FixtureDir: filepath.Join(root, "fixture"), Agent: "codex", Case: "conversation.follow-up",
	})
	if err != nil {
		return err
	}
	if fixture.Tool.Version != tag || fixture.Tool.ModuleSum != sum || fixture.Tool.Source != replay.ToolSourceEmbedded {
		return fmt.Errorf("unexpected embedded tool identity: %+v", fixture.Tool)
	}
	if fixture.Current == nil {
		return fmt.Errorf("the installed module has no builtin Codex material")
	}
	recording, err := os.Open(filepath.Join(fixture.Current.Path, "raw", "raw.jsonl"))
	if err != nil {
		return err
	}
	defer recording.Close()
	input, err := os.Create(filepath.Join(root, "input"))
	if err != nil {
		return err
	}
	defer input.Close()
	decoder, encoder := json.NewDecoder(recording), json.NewEncoder(input)
	for decoder.More() {
		var frame struct {
			Direction string          `json:"direction"`
			Wire      json.RawMessage `json:"wire"`
		}
		if err := decoder.Decode(&frame); err != nil {
			return err
		}
		if frame.Direction == "c2s" {
			if err := encoder.Encode(frame.Wire); err != nil {
				return err
			}
		}
	}
	if _, err := input.Seek(0, 0); err != nil {
		return err
	}
	output, err := os.Create(filepath.Join(root, "output"))
	if err != nil {
		return err
	}
	defer output.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	run, err := fixture.StartMockAgent(ctx, replay.MockAgentOptions{},
		replay.StartMockAgentStreams{Reader: input, Writer: output, Stderr: os.Stderr})
	if err != nil {
		return err
	}
	defer run.Abort()
	result, err := run.Wait(ctx)
	if err != nil {
		return err
	}
	execution := result.Execution
	if execution == nil || !execution.Complete || execution.Status != replay.ExecutionStatusPassed || len(execution.Connections) != 1 {
		return fmt.Errorf("incomplete execution: %+v", execution)
	}
	connection := execution.Connections[0]
	if !connection.FullConsumption || !connection.ClientEOF || !connection.CleanupComplete || connection.NativeLaunched {
		return fmt.Errorf("unexpected replay receipt: %+v", connection)
	}
	return nil
}
