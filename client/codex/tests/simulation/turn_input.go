package codexsim

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/client/codex/types"
)

func submitRecordedTurn(ctx context.Context, session *codex.Session, raw json.RawMessage) (types.TurnStartResponse, error) {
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
	var input codex.Input
	if err := json.Unmarshal(raw, &input); err != nil {
		return types.TurnStartResponse{}, err
	}
	submission, err := session.Submit(ctx, input)
	return submission.Response, err
}
