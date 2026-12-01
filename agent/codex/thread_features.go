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

func openWithThreadFeatureDefaults(ctx context.Context, cwd string, options codex.SessionOptions) (*codex.Session, error) {
	if ctx == nil || ctx.Err() != nil {
		return codex.Open(ctx, options)
	}
	// Resolve caller input before the first wire request, particularly the
	// native ShellEnv and MCP validation that Open would otherwise perform.
	resolved, err := options.ResolveConfig()
	if err != nil {
		return nil, err
	}
	if resolved.Resume != nil {
		resume := *resolved.Resume
		resume.Config = withThreadFeatureDefaults(ctx, resolved.Client, cwd, resume.Config)
		resolved.Resume = &resume
	} else {
		resolved.Thread.Config = withThreadFeatureDefaults(ctx, resolved.Client, cwd, resolved.Thread.Config)
	}
	return codex.Open(ctx, resolved)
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
