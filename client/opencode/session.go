package opencode

import (
	"context"
	"net/http"
	"regexp"

	"github.com/zoumo/agent-sdk-go/client/opencode/internal/wire"
)

// Native protocol types used by callers. The generated HTTP client stays private.
type (
	ServerInfo                    = wire.ServerInfo
	SessionInfo                   = wire.SessionInfo
	SessionCreateRequest          = wire.SessionCreateJSONRequestBody
	LocationPublicRef             = wire.LocationPublicRef
	ModelRef                      = wire.ModelRef
	SessionMetadata               = wire.SessionMetadata
	PermissionRule                = wire.PermissionRule
	PermissionRuleset             = wire.PermissionRuleset
	PermissionEffect              = wire.PermissionEffect
	SessionPromptRequest          = wire.SessionPromptJSONRequestBody
	SessionInboxUser              = wire.SessionInboxUser
	SessionInboxDelivery          = wire.SessionInboxDelivery
	PromptAgentAttachment         = wire.PromptAgentAttachment
	PromptInputFileAttachment     = wire.PromptInputFileAttachment
	PromptSkillAttachment         = wire.PromptSkillAttachment
	SessionPermissionReplyRequest = wire.SessionPermissionReplyJSONRequestBody
	PermissionReply               = wire.PermissionReply
	FormInfo                      = wire.FormInfo
	FormField                     = wire.FormField
	FormCreateRequest             = wire.FormCreatePayload
	SessionInboxInfo              = wire.SessionInboxInfo
	SessionMessageInfo            = wire.SessionMessageInfo
	SessionMessagesResponse       = wire.SessionMessagesResponse
	FormReply                     = wire.FormReply
	FormAnswer                    = wire.FormAnswer
	FormValue                     = wire.FormValue
)

const (
	SessionInboxDeliverySteer = wire.Steer
	SessionInboxDeliveryQueue = wire.Queue
)

var validID = regexp.MustCompile("^[a-zA-Z0-9_-]+$")

func (c *Client) Info(ctx context.Context) (*ServerInfo, error) {
	var info ServerInfo
	err := c.call(ctx, &info, func(ctx context.Context) (*http.Response, error) {
		return c.api.ServerInfo(ctx)
	})
	if err != nil {
		return nil, err
	}
	if info.Version == "" {
		return nil, ErrProtocol
	}
	return &info, nil
}

func (c *Client) CreateSession(ctx context.Context, req *SessionCreateRequest) (*SessionInfo, error) {
	if req == nil {
		return nil, ErrRequest
	}
	return c.session(ctx, req.ID, func(ctx context.Context) (*http.Response, error) {
		return c.api.SessionCreate(ctx, *req)
	})
}

func (c *Client) GetSession(ctx context.Context, id string) (*SessionInfo, error) {
	if !validID.MatchString(id) {
		return nil, ErrRequest
	}
	return c.session(ctx, &id, func(ctx context.Context) (*http.Response, error) {
		return c.api.SessionGet(ctx, id)
	})
}

func (c *Client) session(ctx context.Context, id *string, send func(context.Context) (*http.Response, error)) (*SessionInfo, error) {
	var res struct {
		Data SessionInfo `json:"data"`
	}
	if err := c.call(ctx, &res, send); err != nil {
		return nil, err
	}
	if !validID.MatchString(res.Data.ID) || res.Data.Location.Directory == "" || (id != nil && res.Data.ID != *id) {
		return nil, ErrProtocol
	}
	return &res.Data, nil
}

// Prompt returns the server's inbox receipt. A transport error leaves delivery unknown.
func (c *Client) Prompt(ctx context.Context, sessionID string, req *SessionPromptRequest) (*SessionInboxUser, error) {
	if req == nil || !validID.MatchString(sessionID) {
		return nil, ErrRequest
	}
	var res struct {
		Data SessionInboxUser `json:"data"`
	}
	err := c.call(ctx, &res, func(ctx context.Context) (*http.Response, error) {
		return c.api.SessionPrompt(ctx, sessionID, *req)
	})
	if err != nil {
		return nil, err
	}
	item := &res.Data
	if item.Type != wire.SessionInboxUserTypeUser || !validID.MatchString(item.ID) || item.SessionID != sessionID || (req.ID != nil && item.ID != *req.ID) {
		return nil, ErrProtocol
	}
	if !item.Delivery.Valid() {
		return nil, ErrProtocol
	}
	return item, nil
}

// Interrupt targets the current execution without resuming pending items.
func (c *Client) Interrupt(ctx context.Context, id string) (bool, error) {
	if !validID.MatchString(id) {
		return false, ErrRequest
	}
	// Distinguish a missing field from an idle session.
	var res struct {
		Interrupted *bool `json:"interrupted"`
	}
	err := c.call(ctx, &res, func(ctx context.Context) (*http.Response, error) {
		return c.api.SessionInterrupt(ctx, id, nil)
	})
	if err != nil {
		return false, err
	}
	if res.Interrupted == nil {
		return false, ErrProtocol
	}
	return *res.Interrupted, nil
}

func (c *Client) ReplyPermission(ctx context.Context, sessionID, requestID string, req *SessionPermissionReplyRequest) error {
	if req == nil || !validID.MatchString(sessionID) || !validID.MatchString(requestID) {
		return ErrRequest
	}
	return c.call(ctx, nil, func(ctx context.Context) (*http.Response, error) {
		return c.api.SessionPermissionReply(ctx, sessionID, requestID, *req)
	})
}

func (c *Client) ReplyForm(ctx context.Context, sessionID, formID string, req *FormReply) error {
	if req == nil || !validID.MatchString(sessionID) || !validID.MatchString(formID) {
		return ErrRequest
	}
	return c.call(ctx, nil, func(ctx context.Context) (*http.Response, error) {
		return c.api.SessionFormReply(ctx, sessionID, formID, *req)
	})
}

func (c *Client) ListInbox(ctx context.Context, id string) ([]SessionInboxInfo, error) {
	if !validID.MatchString(id) {
		return nil, ErrRequest
	}
	var res struct{ Data []SessionInboxInfo }
	err := c.call(ctx, &res, func(ctx context.Context) (*http.Response, error) { return c.api.SessionInboxList(ctx, id) })
	if err == nil && res.Data == nil {
		return nil, ErrProtocol
	}
	return res.Data, err
}

func (c *Client) GetMessage(ctx context.Context, id, messageID string) (*SessionMessageInfo, error) {
	if !validID.MatchString(id) || !validID.MatchString(messageID) {
		return nil, ErrRequest
	}
	var res struct{ Data *SessionMessageInfo }
	if err := c.call(ctx, &res, func(ctx context.Context) (*http.Response, error) { return c.api.SessionMessageGet(ctx, id, messageID) }); err != nil {
		return nil, err
	}
	if res.Data == nil {
		return nil, ErrProtocol
	}
	return res.Data, nil
}

func (c *Client) ListForms(ctx context.Context, id string) ([]FormInfo, error) {
	if !validID.MatchString(id) {
		return nil, ErrRequest
	}
	var res struct{ Data []FormInfo }
	if err := c.call(ctx, &res, func(ctx context.Context) (*http.Response, error) { return c.api.SessionFormList(ctx, id) }); err != nil {
		return nil, err
	}
	if res.Data == nil {
		return nil, ErrProtocol
	}
	for _, form := range res.Data {
		if form.SessionID != id || !validID.MatchString(form.ID) || len(form.Fields) == 0 {
			return nil, ErrProtocol
		}
	}
	return res.Data, nil
}

func (c *Client) CreateForm(ctx context.Context, id string, req *FormCreateRequest) (*FormInfo, error) {
	if !validID.MatchString(id) || req == nil {
		return nil, ErrRequest
	}
	var res struct{ Data FormInfo }
	if err := c.call(ctx, &res, func(ctx context.Context) (*http.Response, error) { return c.api.SessionFormCreate(ctx, id, *req) }); err != nil {
		return nil, err
	}
	if res.Data.SessionID != id || !validID.MatchString(res.Data.ID) || (req.ID != nil && res.Data.ID != *req.ID) {
		return nil, ErrProtocol
	}
	return &res.Data, nil
}

func (c *Client) CancelForm(ctx context.Context, id, formID string) error {
	if !validID.MatchString(id) || !validID.MatchString(formID) {
		return ErrRequest
	}
	return c.call(ctx, nil, func(ctx context.Context) (*http.Response, error) {
		return c.api.SessionFormCancel(ctx, id, formID, nil)
	})
}

// ListMessages reads one page, newest first. Pass nil for the first page.
func (c *Client) ListMessages(ctx context.Context, id string, cursor *string) (*SessionMessagesResponse, error) {
	if !validID.MatchString(id) {
		return nil, ErrRequest
	}
	var page SessionMessagesResponse
	err := c.call(ctx, &page, func(ctx context.Context) (*http.Response, error) {
		return c.api.SessionMessageList(ctx, id, &wire.SessionMessageListParams{Cursor: cursor})
	})
	if err != nil {
		return nil, err
	}
	if page.Data == nil {
		return nil, ErrProtocol
	}
	return &page, nil
}

func (c *Client) SwitchModel(ctx context.Context, id string, model ModelRef) error {
	if !validID.MatchString(id) {
		return ErrRequest
	}
	return c.call(ctx, nil, func(ctx context.Context) (*http.Response, error) {
		return c.api.SessionSwitchModel(ctx, id, wire.SessionSwitchModelJSONRequestBody{Model: model})
	})
}

// ListChildren reads the direct children of one session, following the server's
// cursor (which carries the original parent filter) across pages.
func (c *Client) ListChildren(ctx context.Context, parentID string) ([]SessionInfo, error) {
	if !validID.MatchString(parentID) || parentID == "null" {
		return nil, ErrRequest
	}
	var children []SessionInfo
	seen := make(map[string]bool)
	params := wire.SessionListParams{ParentID: &parentID}
	for {
		var page wire.SessionsResponse
		err := c.call(ctx, &page, func(ctx context.Context) (*http.Response, error) {
			return c.api.SessionList(ctx, &params)
		})
		if err != nil {
			return nil, err
		}
		if page.Data == nil {
			return nil, ErrProtocol
		}
		for _, child := range page.Data {
			if child.ParentID == nil || *child.ParentID != parentID || child.ID == parentID || !validID.MatchString(child.ID) {
				return nil, ErrProtocol
			}
		}
		children = append(children, page.Data...)
		next := page.Cursor.Next
		if next == nil {
			return children, nil
		}
		if *next == "" || seen[*next] {
			return nil, ErrProtocol
		}
		seen[*next] = true
		params = wire.SessionListParams{Cursor: next}
	}
}
