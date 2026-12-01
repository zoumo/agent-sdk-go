package replay

import (
	"errors"

	"github.com/zoumo/agent-sdk-go/replay/internal/protocol/rawjson"
)

type antigravityAdapter struct{ requests }

func (a *antigravityAdapter) client(expected, actual rawjson.Value) (bool, error) {
	recordedID, hasID, request, err := acpFrame(expected)
	if err != nil {
		return false, err
	}
	liveID, liveHasID, liveRequest, err := acpFrame(actual)
	if err != nil {
		return false, err
	}
	if hasID != liveHasID || request != liveRequest {
		return false, errors.New("client ACP frame kind mismatch")
	}
	if !hasID {
		return false, match(expected, actual)
	}
	key, _ := identity(recordedID, false)
	if !request {
		if err := match(expected, actual); err != nil {
			return false, err
		}
		return true, a.answer(key)
	}
	live, _ := identity(liveID, false)
	normalized, err := actual.Replace([]string{"id"}, recordedID)
	if err != nil {
		return false, err
	}
	if err := match(expected, normalized); err != nil {
		return false, err
	}
	return false, a.bind(key, live, liveID)
}

func (a *antigravityAdapter) server(expected rawjson.Value) (rawjson.Value, error) {
	recordedID, hasID, request, err := acpFrame(expected)
	if err != nil || !hasID {
		return expected, err
	}
	key, _ := identity(recordedID, false)
	if request {
		return expected, a.reverse(key)
	}
	live, err := a.response(key)
	if err != nil {
		return rawjson.Value{}, err
	}
	return expected.Replace([]string{"id"}, live)
}

func acpFrame(frame rawjson.Value) (value rawjson.Value, hasID, request bool, err error) {
	if stringMember(frame, "jsonrpc") != "2.0" {
		return value, false, false, errors.New("ACP frame requires JSON-RPC 2.0")
	}
	value, hasID = frame.Member("id")
	if hasID {
		if _, err := identity(value, false); err != nil {
			return value, false, false, err
		}
	}
	_, request = frame.Member("method")
	_, result := frame.Member("result")
	_, failure := frame.Member("error")
	switch {
	case request && stringMember(frame, "method") != "" && !result && !failure:
	case !request && hasID && result != failure:
	default:
		return value, false, false, errors.New("invalid ACP JSON-RPC envelope")
	}
	return value, hasID, request, nil
}
