// session-replay-offline resumes through the real SDK adapter and a synthetic peer.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
	"github.com/zoumo/agent-sdk-go/client/codex"
)

func main() {
	var err error
	if len(os.Args) == 3 && os.Args[1] == "--synthetic-peer" {
		err = servePeer(os.Args[2])
	} else {
		for _, mode := range []string{"ordered", "empty", "failed", "ordinary"} {
			if err = run(mode); err != nil {
				break
			}
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(mode string) (err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	observed := make(chan struct{})
	core := agentcodex.New(agentcodex.Config{
		Stdio:         codex.StdioOptions{Executable: executable, Args: []string{"--synthetic-peer", mode}},
		MeterProvider: observationMeter{observed: observed},
	})
	if _, err := core.Start(ctx); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, core.Stop(context.Background())) }()
	options := agent.ResumeOptions{SessionID: "saved", OpenOptions: agent.OpenOptions{Cwd: "/synthetic"}}
	if mode == "ordinary" {
		return ordinaryResume(ctx, core, options)
	}

	// Attach using a request-scoped context. The replay stream has its own lifetime.
	attach, finishAttach := context.WithCancel(ctx)
	var replay agent.ReplayCore = core
	session, err := replay.ResumeWithReplay(attach, options)
	finishAttach()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, session.Close(context.WithoutCancel(ctx))) }()
	if source := session.ReplaySource(); source.SessionID != session.ID() || source.Scope != agent.HistoryMainSession {
		return errors.New("unexpected attached history source")
	}
	stream, err := session.Events()
	if err != nil {
		return err
	}

	// The synthetic peer releases its first history response after the SDK has
	// accepted a live event. This handshake belongs to the fixture.
	gate := make(chan error, 1)
	go func() { gate <- releaseHistory(ctx, core, observed) }()
	streamErr := consumeReplay(ctx, mode, session, stream)
	return errors.Join(streamErr, <-gate)
}

func consumeReplay(ctx context.Context, mode string, session agent.ReplaySession, stream agent.EventStream) error {
	if mode != "empty" {
		event, err := stream.Next(ctx)
		if err != nil {
			return err
		}
		if event.Type() != agent.EventAgentMessage || event.Replay == nil || event.Replay.NativeRecordID != "retained" {
			return fmt.Errorf("%s: first event is %s, want retained message", mode, event.Type())
		}
		fmt.Println(mode, "history", event.Replay.NativeRecordID)
	}

	event, err := stream.Next(ctx)
	if mode == "failed" {
		if err == nil {
			return fmt.Errorf("want boundary failure after history, got %s", event.Type())
		}
		if !strings.Contains(err.Error(), "boundary") {
			return fmt.Errorf("want boundary failure after history: %w", err)
		}
		extra, terminal := stream.Next(ctx)
		if terminal == nil {
			return fmt.Errorf("want stable replay failure, got %s", extra.Type())
		}
		if !errors.Is(terminal, err) {
			return fmt.Errorf("want the original replay failure: %w", terminal)
		}
		fmt.Println(mode, "replay error after history")
		return nil
	}
	if err != nil {
		return err
	}
	completed, ok := event.Payload.(agent.ReplayCompletedPayload)
	if !ok || completed.Verification == "" {
		return fmt.Errorf("%s: want replay completion, got %s", mode, event.Type())
	}
	fmt.Println(mode, event.Type(), completed.Verification)
	if err := wantLive(ctx, stream, "early"); err != nil {
		return err
	}
	fmt.Println(mode, "live early")
	if mode == "empty" {
		return nil
	}

	receipt, err := session.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "continue"}}},
	})
	if err != nil {
		return err
	}
	if receipt.Submission != "continued" {
		return fmt.Errorf("unexpected continuation receipt %q", receipt.Submission)
	}
	if err := wantLive(ctx, stream, "after-input"); err != nil {
		return err
	}
	fmt.Println(mode, "same session continued")
	return nil
}

func wantLive(ctx context.Context, stream agent.EventStream, item string) error {
	event, err := stream.Next(ctx)
	if err != nil {
		return err
	}
	if event.Replay != nil || event.Type() != agent.EventAgentMessageChunk || event.ItemID != item {
		return fmt.Errorf("want live item %q, got %s %q", item, event.Type(), event.ItemID)
	}
	return nil
}

func ordinaryResume(ctx context.Context, core agent.Core, options agent.ResumeOptions) (err error) {
	session, err := core.Resume(ctx, options)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, session.Close(context.WithoutCancel(ctx))) }()
	stream, err := session.Events()
	if err != nil {
		return err
	}
	if err := wantLive(ctx, stream, "early"); err != nil {
		return err
	}
	fmt.Println("ordinary live early")
	return nil
}
