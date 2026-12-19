package opencode

import (
	"context"
	"net/http"
	"regexp"

	v2 "github.com/acksell/opencode-go-sdk/sdk/v2"
)

var validID = regexp.MustCompile("^[a-zA-Z0-9_-]+$")

func (c *Client) Info(ctx context.Context) (*v2.ServerInfo, error) {
	var info v2.ServerInfo
	if err := c.call(ctx, http.MethodGet, "info", nil, &info); err != nil {
		return nil, err
	}
	if info.Version == "" {
		return nil, ErrProtocol
	}
	return &info, nil
}

func (c *Client) CreateSession(ctx context.Context, req *v2.SessionCreateRequest) (*v2.SessionInfo, error) {
	if req == nil {
		return nil, ErrRequest
	}
	var res v2.SessionCreateResponse
	if err := c.call(ctx, http.MethodPost, "session", req, &res); err != nil {
		return nil, err
	}
	if !validSession(res.Data) || (req.ID != nil && res.Data.ID != *req.ID) {
		return nil, ErrProtocol
	}
	return res.Data, nil
}

func validSession(s *v2.SessionInfo) bool {
	return s != nil && validID.MatchString(s.ID) && s.Location != nil && s.Location.Directory != ""
}

func (c *Client) GetSession(ctx context.Context, id v2.SessionID) (*v2.SessionInfo, error) {
	if !validID.MatchString(id) {
		return nil, ErrRequest
	}
	var res v2.SessionGetResponse
	if err := c.call(ctx, http.MethodGet, "session/"+id, nil, &res); err != nil {
		return nil, err
	}
	if !validSession(res.Data) || res.Data.ID != id {
		return nil, ErrProtocol
	}
	return res.Data, nil
}

// Prompt returns the server's inbox receipt. A transport error leaves delivery unknown.
func (c *Client) Prompt(ctx context.Context, req *v2.SessionPromptRequest) (*v2.SessionInboxUser, error) {
	if req == nil || !validID.MatchString(req.SessionID) {
		return nil, ErrRequest
	}
	var res v2.SessionPromptResponse
	if err := c.call(ctx, http.MethodPost, "session/"+req.SessionID+"/prompt", req, &res); err != nil {
		return nil, err
	}
	item := res.Data
	if item == nil || item.Type != v2.SessionInboxUserTypeUser || !validID.MatchString(item.ID) || item.SessionID != req.SessionID || (req.ID != nil && item.ID != *req.ID) {
		return nil, ErrProtocol
	}
	if item.Delivery != v2.SessionInboxDeliverySteer && item.Delivery != v2.SessionInboxDeliveryQueue {
		return nil, ErrProtocol
	}
	return item, nil
}

// Interrupt targets the current execution without resuming pending items.
func (c *Client) Interrupt(ctx context.Context, id v2.SessionID) (bool, error) {
	if !validID.MatchString(id) {
		return false, ErrRequest
	}
	// Distinguish a missing field from an idle session.
	var res struct {
		Interrupted *bool `json:"interrupted"`
	}
	if err := c.call(ctx, http.MethodPost, "session/"+id+"/interrupt", nil, &res); err != nil {
		return false, err
	}
	if res.Interrupted == nil {
		return false, ErrProtocol
	}
	return *res.Interrupted, nil
}

func (c *Client) ReplyPermission(ctx context.Context, req *v2.SessionPermissionReplyRequest) error {
	if req == nil || !validID.MatchString(req.SessionID) || !validID.MatchString(req.RequestID) {
		return ErrRequest
	}
	return c.call(ctx, http.MethodPost, "session/"+req.SessionID+"/permission/"+req.RequestID+"/reply", req, nil)
}

func (c *Client) ReplyForm(ctx context.Context, req *v2.FormReply) error {
	if req == nil || !validID.MatchString(req.SessionID) || !validID.MatchString(req.FormID) {
		return ErrRequest
	}
	return c.call(ctx, http.MethodPost, "session/"+req.SessionID+"/form/"+req.FormID+"/reply", req, nil)
}
