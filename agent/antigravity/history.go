package antigravity

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"

	"github.com/zoumo/agent-sdk-go/agent"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
)

var _ agent.HistoryReader = (*Core)(nil)

// ReadMainHistory reads the user and assistant content that ACP emits during
// session/load. The returned chunks preserve the native delivery order.
func (c *Core) ReadMainHistory(ctx context.Context, opts agent.MainHistoryOptions) (agent.MainHistory, error) {
	var history agent.MainHistory
	err := c.leases.Use(ctx, func(ctx context.Context, _ struct{}) error {
		var err error
		history, err = c.readMainHistory(ctx, opts)
		return err
	})
	return history, err
}

func (c *Core) readMainHistory(ctx context.Context, opts agent.MainHistoryOptions) (history agent.MainHistory, err error) {
	open := agent.OpenOptions{Cwd: opts.Cwd, ProcessEnv: opts.ProcessEnv}
	if err := validateOptions(open, &opts.SessionID); err != nil {
		return agent.MainHistory{}, err
	}
	if err := ctx.Err(); err != nil {
		return agent.MainHistory{}, err
	}
	client, err := c.startClient(ctx, native.ProcessOptions{
		ConnectionOptions: native.ConnectionOptions{Limits: c.config.Limits},
		Cwd:               opts.Cwd,
		Env:               processEnv(opts.ProcessEnv),
		Sandbox:           true,
	})
	if err != nil {
		return agent.MainHistory{}, err
	}
	// A transport write may still be blocked when the caller cancels.
	stopCancel := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer func() {
		stopCancel()
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if closeErr := operationError("read_history_close", false, client.Close()); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
		if err != nil {
			history = agent.MainHistory{}
		}
	}()

	initialized, err := c.initialize(ctx, client)
	if err != nil {
		return agent.MainHistory{}, err
	}
	if !initialized.AgentCapabilities.LoadSession {
		return agent.MainHistory{}, unsupported("read_history_load_unsupported", "Antigravity did not advertise ACP session/load")
	}
	updates, err := client.LoadSessionHistory(ctx, opts.SessionID, native.SessionOptions{Cwd: opts.Cwd})
	if err != nil {
		return agent.MainHistory{}, historyError(err)
	}
	messages := make([]agent.HistoryMessage, 0, len(updates))
	for _, update := range updates {
		if err := ctx.Err(); err != nil {
			return agent.MainHistory{}, err
		}
		content, err := historyContent(update.Content)
		if err != nil {
			return agent.MainHistory{}, &agent.Error{
				Code: agent.ErrorUnavailable, Reason: "read_history_invalid_content",
				Message: "Antigravity history contained an invalid or unsupported content block",
			}
		}
		role := agent.HistoryRoleUser
		if update.Kind == "agent_message_chunk" {
			role = agent.HistoryRoleAssistant
		}
		messages = append(messages, agent.HistoryMessage{Role: role, Content: content})
	}
	return agent.MainHistory{
		SessionID: opts.SessionID,
		Messages:  messages,
		Limitations: []agent.HistoryLimitation{
			agent.HistoryNoMessageBoundaries, agent.HistoryNoNativeRecordIDs,
			agent.HistoryNoNativeParentChain, agent.HistoryNoNativeCursor, agent.HistoryNoNativePagination,
		},
	}, nil
}

func historyContent(raw json.RawMessage) (agent.ContentBlock, error) {
	var content agent.ContentBlock
	if err := json.Unmarshal(raw, &content); err == nil {
		return content, nil
	}

	// ACP allows _meta on the chunk content and its nested objects.
	// The unified content block carries the content and annotations.
	var fields map[string]json.RawMessage
	if err := jsonv2.Unmarshal(raw, &fields); err != nil {
		return content, err
	}
	delete(fields, "_meta")
	for _, key := range []string{"annotations", "resource"} {
		value, present := fields[key]
		if !present {
			continue
		}
		var nested map[string]json.RawMessage
		if err := jsonv2.Unmarshal(value, &nested); err != nil {
			return content, err
		}
		delete(nested, "_meta")
		encoded, err := json.Marshal(nested)
		if err != nil {
			return content, err
		}
		fields[key] = encoded
	}
	normalized, err := json.Marshal(fields)
	if err != nil {
		return content, err
	}
	err = json.Unmarshal(normalized, &content)
	return content, err
}

func historyError(err error) error {
	switch {
	case errors.Is(err, native.ErrHistoryIdentityMismatch):
		return &agent.Error{Code: agent.ErrorUnavailable, Reason: "read_history_identity_mismatch", Message: "Antigravity history had a conflicting session ID", Cause: err}
	case errors.Is(err, native.ErrHistoryInteraction):
		return &agent.Error{Code: agent.ErrorUnavailable, Reason: "read_history_unexpected_interaction", Message: "Antigravity requested an interaction during history read", Cause: err}
	case errors.Is(err, native.ErrHistoryTooLarge):
		return &agent.Error{Code: agent.ErrorResourceExhausted, Reason: "read_history_too_large", Message: "Antigravity history exceeded the configured byte limit", Cause: err}
	default:
		return operationError("read_history", false, err)
	}
}
