// Change a synthetic session’s model and effort and inspect the acceptance receipts.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/examples/internal/offline"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	ctx := context.Background()
	provider := offline.NewCore("codex")
	_, err := provider.Start(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = provider.Stop(ctx) }()

	session, err := provider.Open(ctx, agent.OpenOptions{
		Cwd: "/synthetic",
		Config: agent.SessionConfig{
			Model:  " Caller/Model v2 ",
			Effort: " Native/High ",
		},
	})
	if err != nil {
		return err
	}
	defer func() { _ = session.Close(ctx) }()
	controller, ok := session.(agent.ConfigController)
	if !ok {
		return errors.New("session does not support configuration changes")
	}

	modelReceipt, err := controller.SetConfig(
		ctx,
		agent.ConfigChange{
			ID:    agent.ConfigModel,
			Value: "next/model",
		},
	)
	if err != nil {
		return err
	}
	fmt.Printf(
		"model id=%s value=%q sent=%t accepted=%t\n",
		modelReceipt.Change.ID,
		modelReceipt.Change.Value,
		*modelReceipt.Acceptance.Sent,
		*modelReceipt.Acceptance.NativeAccepted,
	)

	effortReceipt, err := controller.SetConfig(
		ctx,
		agent.ConfigChange{
			ID:    agent.ConfigEffort,
			Value: "next/effort",
		},
	)
	if err != nil {
		return err
	}
	fmt.Printf(
		"effort id=%s value=%q sent=%t accepted=%t\n",
		effortReceipt.Change.ID,
		effortReceipt.Change.Value,
		*effortReceipt.Acceptance.Sent,
		*effortReceipt.Acceptance.NativeAccepted,
	)
	return nil
}
