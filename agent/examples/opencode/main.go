// Command opencode opens or resumes one session and streams a single reply.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/opencode"
)

func main() {
	endpoint := flag.String("connect", "", "URL of a running OpenCode Server")
	bin := flag.String("bin", "opencode", "local OpenCode executable")
	dir := flag.String("cwd", "", "absolute project directory on the server")
	id := flag.String("resume", "", "native session ID")
	prompt := flag.String("prompt", "Reply exactly OK without using tools.", "text to send")
	flag.Parse()
	config := agentopencode.Config{}
	if *endpoint == "" {
		config.Launch = &agentopencode.LaunchOptions{Executable: *bin, Dir: *dir}
	} else {
		config.Connect = agentopencode.Endpoint(*endpoint)
		config.Connect.Password = os.Getenv("OPENCODE_SERVER_PASSWORD")
	}
	opts := agent.OpenOptions{Cwd: *dir, Config: agent.SessionConfig{Model: "magpie/group/free-worker"}, DisableNativeEvents: true}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	err := run(ctx, agentopencode.New(config), opts, *id, *prompt)
	cancel()
	if err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, core agent.Core, opts agent.OpenOptions, id, prompt string) (err error) {
	if _, err = core.Start(ctx); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, core.Stop(context.WithoutCancel(ctx))) }()
	var session agent.Session
	if id == "" {
		session, err = core.Open(ctx, opts)
	} else {
		session, err = core.Resume(ctx, agent.ResumeOptions{SessionID: id, OpenOptions: opts})
	}
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, session.Close(context.WithoutCancel(ctx))) }()
	fmt.Fprintln(os.Stderr, session.ID())
	stream, err := session.Events()
	if err != nil {
		return err
	}
	receipt, err := session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: prompt}}}})
	if err != nil {
		return err
	}
	if receipt.Result != agent.InputApplied {
		return errors.New("input was not applied")
	}
	for {
		event, err := stream.Next(ctx)
		if err != nil {
			return err
		}
		switch p := event.Payload.(type) {
		case agent.MessageChunk:
			for _, block := range p.Content {
				if block.Text != nil {
					fmt.Print(block.Text.Text)
				}
			}
		case agent.InteractionRequestedPayload:
			return errors.New("interaction requires a caller that handles Answer")
		case agent.StateUpdatePayload:
			if p.State == agent.StateIdle {
				fmt.Println()
				if p.StopReason != "succeeded" {
					return fmt.Errorf("execution ended with %s", p.StopReason)
				}
				return nil
			}
		}
	}
}
