package agentcodex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/client/codex/types"
)

const multiAgentV2 = "features.multi_agent_v2"

func resolveThreadFeatures(ctx context.Context, cwd string, disableSubagents bool, options codex.SessionOptions) (codex.SessionOptions, error) {
	if ctx == nil {
		return options, nil
	}
	if err := ctx.Err(); err != nil {
		return codex.SessionOptions{}, err
	}
	// Resolve caller input before the first wire request, particularly the
	// native ShellEnv and MCP validation that Open would otherwise perform.
	resolved, err := options.ResolveConfig()
	if err != nil {
		return codex.SessionOptions{}, err
	}
	if resolved.Resume != nil {
		resume := *resolved.Resume
		resume.Config = withThreadFeatures(ctx, resolved.Client, cwd, disableSubagents, resume.Config)
		resolved.Resume = &resume
	} else {
		resolved.Thread.Config = withThreadFeatures(ctx, resolved.Client, cwd, disableSubagents, resolved.Thread.Config)
	}
	return resolved, nil
}

func withThreadFeatures(
	ctx context.Context,
	client *codex.Client,
	cwd string,
	disableSubagents bool,
	config types.Optional[map[string]json.RawMessage],
) types.Optional[map[string]json.RawMessage] {
	if !disableSubagents {
		return withThreadFeatureDefaults(ctx, client, cwd, config)
	}
	overrides, _ := config.Get()
	if overrides == nil {
		overrides = make(map[string]json.RawMessage, 2)
	}
	overrides["features.multi_agent"] = json.RawMessage("false")
	// Codex merges this leaf into either a scalar or a table, so the explicit
	// disablement needs no config/read and preserves the other v2 settings.
	overrides[multiAgentV2+".enabled"] = json.RawMessage("false")
	return types.Some(overrides)
}

func withThreadFeatureDefaults(
	ctx context.Context,
	client *codex.Client,
	cwd string,
	config types.Optional[map[string]json.RawMessage],
) types.Optional[map[string]json.RawMessage] {
	// config/read is a stable method. Read only the fields needed from the
	// effective config, which includes project layers and launch overrides.
	params := struct {
		Cwd string `json:"cwd"`
	}{Cwd: cwd}
	var result struct {
		Config *struct {
			Features map[string]json.RawMessage `json:"features"`
		} `json:"config"`
	}
	if err := client.Call(ctx, "config/read", params, &result); err != nil {
		var rpc *codex.RPCError
		var decode *json.UnmarshalTypeError
		switch {
		case errors.As(err, &rpc):
			slog.WarnContext(ctx, "Codex config/read rejected; skipping thread feature default", "feature", multiAgentV2, "rpc.code", rpc.Code)
		case errors.As(err, &decode):
			slog.WarnContext(ctx, "Codex config/read returned invalid configuration; skipping thread feature default", "feature", multiAgentV2)
		default:
			slog.WarnContext(ctx, "Codex config/read failed; skipping thread feature default", "feature", multiAgentV2)
		}
		return config
	}
	if result.Config == nil {
		slog.WarnContext(ctx, "Codex config/read returned no configuration; skipping thread feature default", "feature", multiAgentV2)
		return config
	}

	key, err := multiAgentV2DefaultKey(result.Config.Features["multi_agent_v2"])
	if err != nil {
		slog.WarnContext(ctx, "Codex config/read returned an invalid feature value; skipping thread feature default", "feature", multiAgentV2)
		return config
	}
	if key == "" {
		return config
	}
	overrides, _ := config.Get()
	if overrides == nil {
		overrides = make(map[string]json.RawMessage, 1)
	}
	overrides[key] = json.RawMessage("true")
	return types.Some(overrides)
}

func multiAgentV2DefaultKey(value json.RawMessage) (string, error) {
	switch string(bytes.TrimSpace(value)) {
	case "", "null":
		return multiAgentV2, nil
	case "true", "false":
		return "", nil
	}
	var table struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.Unmarshal(value, &table); err != nil {
		return "", err
	}
	if table.Enabled != nil {
		return "", nil
	}
	// Set only the leaf so Codex retains the rest of the feature table.
	return multiAgentV2 + ".enabled", nil
}
