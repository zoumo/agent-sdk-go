package antigravity

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strconv"

	acp "github.com/ironpark/acp-go"
	"github.com/ironpark/acp-go/acp1"
	schema "github.com/ironpark/acp-go/schema/v1"

	"github.com/zoumo/agent-sdk-go/internal/antigravitycontrol"
)

type acpV1 struct {
	conn            *acp1.ClientSideConnection
	wire            *wireTransport
	lifetime        context.Context
	elicitationForm bool
}

func newACPV1(c *Client, options ConnectionOptions) *acpV1 {
	handlers := &v1Client{client: c}
	conn := acp1.NewClientSideConnection(func(*acp1.ClientSideConnection) acp1.Client {
		if options.ElicitationForm {
			return &v1ElicitationClient{v1Client: handlers}
		}
		return handlers
	}, c.transport, acp.WithMiddleware(handlers.middleware()))
	return &acpV1{conn: conn, wire: c.transport, lifetime: c.lifetime, elicitationForm: options.ElicitationForm}
}

func (p *acpV1) run() error {
	// The transport signals peer shutdown to interaction handlers immediately.
	// Keep the binding alive until it drains notifications read before EOF.
	return p.conn.Start(context.Background())
}

func (p *acpV1) initialize(ctx context.Context, info *Implementation, response *InitializeResponse) error {
	params := schema.InitializeRequest{ProtocolVersion: acp1.ProtocolVersion}
	if info != nil {
		params.ClientInfo = &schema.Implementation{Name: info.Name, Version: info.Version}
		if info.Title != "" {
			params.ClientInfo.Title = &info.Title
		}
	}
	if p.elicitationForm {
		params.ClientCapabilities = &schema.ClientCapabilities{
			Elicitation: &schema.ElicitationCapabilities{Form: &schema.ElicitationFormCapabilities{}},
		}
	}
	err := p.call(ctx, schema.AgentMethodsInitialize, &params, &response.Response, response)
	if err == nil && response.ProtocolVersion != acp1.ProtocolVersion {
		return p.wire.fail(fmt.Errorf("%w: unsupported ACP protocol version %d", ErrProtocol, response.ProtocolVersion))
	}
	return err
}

// Use the binding's raw RPC entry point where its response schema omits
// Antigravity fields or where the peer uses an older request shape.
func (p *acpV1) call(ctx context.Context, method string, params any, receipt *Response, result any) error {
	return p.callWithLoad(ctx, method, params, receipt, result, nil)
}

func (p *acpV1) callWithLoad(ctx context.Context, method string, params any, receipt *Response, result any, load *loadObservation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	token, call, err := p.wire.begin(method)
	if err != nil {
		return err
	}
	call.load = load
	_, err = p.conn.ExtMethod(ctx, token, params)
	receipt.Sent, receipt.Raw = p.wire.finish(token, call, err)
	if !receipt.Sent {
		return p.result(ctx, err, nil, nil)
	}
	return p.result(ctx, err, receipt.Raw, result)
}

const sessionCancelMethod = schema.AgentMethodsSessionCancel

func (p *acpV1) cancel(ctx context.Context, id string) (<-chan error, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	token, call, err := p.wire.begin(sessionCancelMethod)
	if err != nil {
		return nil, err
	}
	call.sessionID = id
	completed := make(chan error, 1)
	go func() {
		defer close(completed)
		err := p.conn.ExtNotification(ctx, token, &schema.CancelNotification{SessionID: schema.SessionID(id)})
		if err == nil {
			select {
			case <-call.ready:
			case <-p.wire.ctx.Done():
			case <-ctx.Done():
			}
		}
		sent, _ := p.wire.finish(token, call, err)
		if sent {
			completed <- nil
		} else if call.attempted {
			completed <- errors.Join(ErrCancelOutcomeUnknown, p.result(ctx, err, nil, nil))
		} else {
			completed <- p.result(ctx, err, nil, nil)
		}
	}()
	select {
	case err := <-completed:
		return nil, err
	case <-ctx.Done():
		select {
		case err := <-completed:
			return nil, err
		default:
		}
		if p.wire.abandonUnclaimed(call) {
			return nil, ctx.Err()
		}
		return completed, errors.Join(ErrCancelOutcomeUnknown, ctx.Err())
	}
}

func (p *acpV1) result(ctx context.Context, callErr error, raw json.RawMessage, result any) error {
	if len(raw) != 0 && ctx.Err() == nil {
		return decodeRPCResult(raw, result)
	}
	if err := ctx.Err(); err != nil && context.Cause(p.wire.ctx) == nil { //nolint:contextcheck // Inspects transport lifetime cause, not a new context.
		return err
	}
	if cause := context.Cause(p.wire.ctx); cause != nil { //nolint:contextcheck // Inspects transport lifetime cause, not a new context.
		return cause
	}
	if errors.Is(callErr, context.Canceled) || errors.Is(callErr, context.DeadlineExceeded) {
		return callErr
	}
	return ErrProtocol
}

func decodeRPCResult(raw json.RawMessage, result any) error {
	var msg struct {
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return ErrProtocol
	}
	return decodeRPCPayload(raw, msg.Result, msg.Error, result)
}

func decodeRPCPayload(raw, resultJSON, errorJSON []byte, result any) error {
	if len(errorJSON) != 0 {
		var rejection *RPCError
		if json.Unmarshal(errorJSON, &rejection) != nil {
			return ErrProtocol
		}
		if rejection != nil {
			rejection.Raw = raw
			return rejection
		}
	}
	if result != nil && json.Unmarshal(resultJSON, result) != nil {
		return ErrProtocol
	}
	return nil
}

func (p *acpV1) prompt(ctx context.Context, id string, blocks []ContentBlock, options PromptOptions) (PromptResponse, error) { //nolint:contextcheck // Admitted prompts run on connection lifetime, not the admission ctx.
	var response PromptResponse
	prompt := make([]schema.ContentBlock, 0, len(blocks))
	for _, block := range blocks {
		content := struct {
			ContentBlock
			Text *string `json:"text,omitzero"`
		}{ContentBlock: block}
		if block.Type == "text" || block.Text != "" {
			content.Text = &block.Text
		}
		data, err := jsonv2.Marshal(content)
		if err != nil {
			return response, ErrProtocol
		}
		var native schema.ContentBlock
		if err := jsonv2.Unmarshal(data, &native, schema.Validated()); err != nil {
			return response, ErrProtocol
		}
		prompt = append(prompt, native)
	}

	write := options.Write
	if write == nil {
		write = &PromptWrite{}
	}
	if write.state.Load() == promptWithdrawn {
		return response, ErrPromptWithdrawn
	}
	token, call, err := p.wire.begin(schema.AgentMethodsSessionPrompt)
	if err != nil {
		return response, err
	}
	call.observationID = options.ObservationID
	call.sessionID = id
	requestCtx, cancel := context.WithCancel(p.lifetime)
	defer cancel()
	call.promptWrite = write
	call.cancelPrompt = cancel
	call.promptState = antigravitycontrol.PromptWriteStateFromContext(ctx)
	if call.promptState == nil {
		call.promptState = &antigravitycontrol.PromptWriteState{}
	}
	params := &schema.PromptRequest{
		SessionID: schema.SessionID(id),
		Prompt:    prompt,
		Meta:      schema.Meta{localPromptToken: jsontext.Value(strconv.Quote(token))},
	}
	wait := make(chan error, 1)
	go func() {
		_, err := p.conn.Prompt(requestCtx, params)
		wait <- err
	}()

	awaitAdmitted := func() {
		select {
		case <-call.ready:
			if call.sent && options.OnSent != nil {
				options.OnSent()
			}
			err = <-wait
			response.Sent, response.Raw = p.wire.finish(token, call, err)
		case err = <-wait:
			response.Sent, response.Raw = p.wire.finish(token, call, err)
			if response.Sent && options.OnSent != nil {
				options.OnSent()
			}
		}
	}

	select {
	case <-call.ready:
		if call.sent && options.OnSent != nil {
			options.OnSent()
		}
		err = <-wait
		response.Sent, response.Raw = p.wire.finish(token, call, err)
	case err = <-wait:
		response.Sent, response.Raw = p.wire.finish(token, call, err)
		if response.Sent && options.OnSent != nil {
			options.OnSent()
		}
	case <-ctx.Done():
		if write.Withdraw() {
			cancel()
			err = <-wait
			response.Sent, response.Raw = p.wire.finish(token, call, err)
			if !response.Sent {
				return response, p.result(ctx, ctx.Err(), nil, nil)
			}
		} else if write.state.Load() == promptWithdrawn {
			cancel()
			err = <-wait
			response.Sent, response.Raw = p.wire.finish(token, call, err)
			if !response.Sent {
				return response, ErrPromptWithdrawn
			}
		} else {
			awaitAdmitted()
		}
	}
	if !response.Sent {
		if write.state.Load() == promptWithdrawn {
			return response, ErrPromptWithdrawn
		}
		return response, p.result(ctx, err, nil, nil)
	}
	err = p.promptResult(context.WithoutCancel(ctx), err, &response)
	return response, err
}

func (p *acpV1) promptResult(ctx context.Context, callErr error, response *PromptResponse) error {
	err := p.result(ctx, callErr, response.Raw, response)
	if err == nil && response.StopReason == "" {
		return ErrProtocol
	}
	return err
}

type rawFrameKey struct{}

type v1Client struct{ client *Client }

func (h *v1Client) middleware() acp.Middleware {
	return acp.Middleware{
		Request: func(next acp.RequestHandler) acp.RequestHandler {
			return func(ctx context.Context, token string, _ jsontext.Value) (any, error) {
				frame := h.client.transport.inboundFrame(token)
				if frame == nil {
					return nil, acp.InvalidRequest("")
				}
				frame.handled = true
				result, err := next(withRawFrame(ctx, frame), frame.method, frame.params)
				if frame.requestReady != nil {
					select {
					case <-frame.requestReady:
						// The validated request was already delivered by its handler.
					default:
						// Keep the input even when protocol dispatch rejects it.
						if publishErr := h.publishRequest(frame, Event{}); publishErr != nil {
							return nil, publishErr
						}
					}
				}
				return result, err
			}
		},
		Notification: func(next acp.NotificationHandler) acp.NotificationHandler {
			return func(ctx context.Context, token string, _ jsontext.Value) error {
				wire := h.client.transport
				frame := wire.inboundFrame(token)
				if frame == nil {
					return ErrProtocol
				}
				defer func() {
					wire.mu.Lock()
					wire.releaseInbound(token)
					wire.mu.Unlock()
				}()
				if frame.promptID != "" {
					return h.publishPromptCompletion(ctx, frame)
				}
				if frame.method == localObservation || frame.method == localInvalidResponse {
					return h.client.publish(Event{
						Raw: frame.raw, InvalidResponse: frame.method == localInvalidResponse,
					}, frame.class)
				}
				ctx = withRawFrame(ctx, frame)
				err := next(ctx, frame.method, frame.params)
				if frame.method != schema.ClientMethodsSessionUpdate {
					return h.client.publish(Event{Raw: frame.raw}, frame.notificationClass())
				}
				if err != nil && !errors.Is(err, ErrInboundOverflow) && !errors.Is(err, ErrProtocol) {
					// Future update variants can precede binding support.
					return h.publishUpdate(ctx, false)
				}
				return err
			}
		},
	}
}

func withRawFrame(ctx context.Context, frame *inboundFrame) context.Context {
	return context.WithValue(ctx, rawFrameKey{}, frame)
}

func (h *v1Client) publishRequest(frame *inboundFrame, event Event) error {
	if frame.requestReady != nil {
		defer close(frame.requestReady)
	}
	event.Raw = frame.raw
	if event.Permission != nil || event.Elicitation != nil {
		return h.client.publish(event, regularFrame)
	}
	return h.client.publish(event, frame.notificationClass())
}

func (f *inboundFrame) notificationClass() frameClass {
	if f.beforeSession && sessionIDIn(f.params) == "" {
		return bootstrapFrame
	}
	return regularFrame
}

func (h *v1Client) SessionUpdate(ctx context.Context, notification *acp1.SessionNotification) error {
	_, unknown := notification.Update.Variant().(schema.SessionUpdateUnknown)
	return h.publishUpdate(ctx, unknown && h.client.transport.observation.Load() != 0)
}

func (h *v1Client) publishPromptCompletion(ctx context.Context, frame *inboundFrame) error {
	response := PromptResponse{Response: Response{Sent: true, Raw: frame.raw}}
	err := h.client.protocol.promptResult(context.WithoutCancel(ctx), nil, &response)
	return h.client.publish(Event{
		Raw:    frame.raw,
		Prompt: &PromptCompletion{ID: frame.promptID, Response: response, Err: err},
	}, frame.class)
}

func (h *v1Client) publishUpdate(ctx context.Context, opaque bool) error {
	frame := ctx.Value(rawFrameKey{}).(*inboundFrame)
	update, err := decodeSessionUpdate(frame.raw, frame.params, opaque)
	if err != nil {
		return h.client.transport.fail(err)
	}
	return h.client.publish(Event{Raw: frame.raw, Update: &update}, regularFrame)
}

func decodeSessionUpdate(raw, payload json.RawMessage, opaque bool) (SessionUpdate, error) {
	var params struct {
		SessionID string          `json:"sessionId"`
		Update    json.RawMessage `json:"update"`
	}
	if json.Unmarshal(payload, &params) != nil || params.SessionID == "" {
		return SessionUpdate{}, ErrProtocol
	}
	var update SessionUpdate
	if opaque {
		// Unknown live variants can reuse known field names with different types.
		var tag struct {
			Kind string `json:"sessionUpdate"`
		}
		if json.Unmarshal(params.Update, &tag) != nil {
			return SessionUpdate{}, ErrProtocol
		}
		update.Kind = tag.Kind
	} else if json.Unmarshal(params.Update, &update) != nil {
		return SessionUpdate{}, ErrProtocol
	}
	if update.Kind == "" {
		return SessionUpdate{}, ErrProtocol
	}
	update.SessionID, update.Payload, update.Raw = params.SessionID, params.Update, raw
	return update, nil
}

func (h *v1Client) RequestPermission(ctx context.Context, native *acp1.RequestPermissionRequest) (*acp1.RequestPermissionResponse, error) {
	frame := ctx.Value(rawFrameKey{}).(*inboundFrame)
	var request PermissionRequest
	if json.Unmarshal(frame.params, &request) != nil {
		return nil, acp.InvalidParams("")
	}
	request.SessionID, request.Raw = string(native.SessionID), frame.raw
	request.ToolCall.SessionID = request.SessionID
	request.answer = newAnswer[string](ctx, h.client.transport.ctx, frame.reply)
	request.allowed = make(map[string]bool, len(request.Options))
	request.byKind = make(map[string]string, len(request.Options))
	for _, option := range request.Options {
		request.allowed[option.ID] = true
		if request.byKind[option.Kind] == "" {
			request.byKind[option.Kind] = option.ID
		}
	}
	if err := h.publishRequest(frame, Event{Permission: &request}); err != nil {
		return nil, err
	}
	choice, err := request.answer.wait()
	if err != nil {
		return nil, err
	}
	if choice == "" {
		return acp1.PermissionCancelled(), nil
	}
	return acp1.PermissionSelected(schema.PermissionOptionID(choice)), nil
}

type v1ElicitationClient struct{ *v1Client }

var _ acp1.ElicitationHandler = (*v1ElicitationClient)(nil)

func (h *v1ElicitationClient) CreateElicitation(ctx context.Context, _ *acp1.CreateElicitationRequest) (*acp1.CreateElicitationResponse, error) {
	frame := ctx.Value(rawFrameKey{}).(*inboundFrame)
	var request ElicitationRequest
	if json.Unmarshal(frame.params, &request) != nil || request.Mode != "form" {
		return nil, acp.InvalidParams("unsupported elicitation")
	}
	request.Raw = frame.raw
	request.answer = newAnswer[json.RawMessage](ctx, h.client.transport.ctx, frame.reply)
	if err := h.publishRequest(frame, Event{Elicitation: &request}); err != nil {
		return nil, err
	}
	reply, err := request.answer.wait()
	if err != nil {
		return nil, err
	}
	var response schema.CreateElicitationResponse
	if err := jsonv2.Unmarshal(reply, &response); err != nil {
		return nil, acp.InternalError("invalid elicitation response")
	}
	return &response, nil
}

func (*v1ElicitationClient) CompleteElicitation(context.Context, *acp1.CompleteElicitationNotification) error {
	return nil // completion notifications apply to URL elicitation
}
