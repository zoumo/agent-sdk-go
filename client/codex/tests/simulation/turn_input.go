package codexsim

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/client/codex/types"
)

func submitRecordedTurn(ctx context.Context, client *codex.Client, session *codex.Session, raw json.RawMessage) (types.TurnStartResponse, error) {
	var params types.TurnStartParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return types.TurnStartResponse{}, err
	}
	if params.ThreadID != session.ThreadID() {
		return types.TurnStartResponse{}, errors.New("foreign input thread")
	}
	if len(params.UnknownFields) != 0 {
		return types.TurnStartResponse{}, errors.New("unsupported recorded turn options")
	}
	if params.ResponsesapiClientMetadataPatch.IsSet() {
		// The Rust driver serializes the unset option as null. Preserve it
		// through the native client because Session.Submit does not expose it.
		if !params.ResponsesapiClientMetadataPatch.IsNull() {
			return types.TurnStartResponse{}, errors.New("unsupported recorded turn options")
		}
		for _, part := range params.Input {
			if len(part.Unknown) != 0 {
				return types.TurnStartResponse{}, codex.ErrInvalidInput
			}
		}
		return client.StartTurn(ctx, params)
	}
	var input codex.Input
	if err := json.Unmarshal(raw, &input); err != nil {
		return types.TurnStartResponse{}, err
	}
	submission, err := session.Submit(ctx, input)
	return submission.Response, err
}
