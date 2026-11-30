package examples_test

import (
	"context"
	"fmt"

	"github.com/zoumo/agent-sdk-go/agent"
)

// Example_configController shows the single runtime configuration entry point.
// A receipt reports the exact change and native acceptance, not a current or
// effective configuration snapshot.
func Example_configController() {
	ctx := context.Background()
	provider := newExampleProvider("codex")
	_, err := provider.Start(ctx)
	mustExample(err)
	defer func() { mustExample(provider.Stop(context.Background())) }()

	session, err := provider.Open(ctx, agent.OpenOptions{
		Cwd: "/synthetic",
		Config: agent.SessionConfig{
			Model:  " Caller/Model v2 ",
			Effort: " Native/High ",
		},
	})
	mustExample(err)
	controller, ok := session.(agent.ConfigController)
	if !ok {
		panic("example session does not implement configuration control")
	}

	modelReceipt, err := controller.SetConfig(
		ctx,
		agent.ConfigChange{
			ID:    agent.ConfigModel,
			Value: "next/model",
		},
	)
	mustExample(err)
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
	mustExample(err)
	fmt.Printf(
		"effort id=%s value=%q sent=%t accepted=%t\n",
		effortReceipt.Change.ID,
		effortReceipt.Change.Value,
		*effortReceipt.Acceptance.Sent,
		*effortReceipt.Acceptance.NativeAccepted,
	)
	mustExample(session.Close(ctx))

	// Output:
	// model id=model value="next/model" sent=true accepted=true
	// effort id=effort value="next/effort" sent=true accepted=true
}
