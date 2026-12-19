package agentopencode_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/opencode"
)

func (p *peer) snapshot(info *opencode.SessionInfo, forms string) {
	p.serveControl(func(w http.ResponseWriter, r *http.Request) {
		switch path.Base(r.URL.Path) {
		case info.ID:
			if r.Method == http.MethodPatch {
				var req opencode.SessionUpdateRequest
				assert.NoError(p.t, json.NewDecoder(r.Body).Decode(&req))
				info.Permissions = req.Permissions
				w.WriteHeader(http.StatusNoContent)
				return
			}
			assert.Equal(p.t, http.MethodGet, r.Method)
			assert.NoError(p.t, json.NewEncoder(w).Encode(map[string]any{"data": info}))
		case "model":
			assert.Equal(p.t, http.MethodPost, r.Method)
			var req struct{ Model opencode.ModelRef }
			assert.NoError(p.t, json.NewDecoder(r.Body).Decode(&req))
			info.Model = &req.Model
			w.WriteHeader(http.StatusNoContent)
		case "message":
			if r.URL.Query().Get("cursor") == "" {
				fmt.Fprint(w, `{"data":[{"type":"user","id":"old"}],"cursor":{"next":"page2"}}`)
			} else {
				assert.Equal(p.t, "page2", r.URL.Query().Get("cursor"))
				fmt.Fprint(w, `{"data":[{"type":"assistant","id":"older","time":{"completed":1}}],"cursor":{}}`)
			}
		case "inbox":
			fmt.Fprintf(w, `{"data":[{"id":"queued","sessionID":%q,"type":"user"}]}`, info.ID)
		case "permission":
			fmt.Fprint(w, `{"data":[]}`)
		case "form":
			fmt.Fprint(w, forms)
		default:
			p.t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func TestResumeAfterStreamLoss(t *testing.T) {
	ctx, oldPeer, oldCore := start(t)
	opts := agent.OpenOptions{Cwd: "/remote", DisableNativeEvents: true}
	old, err := oldCore.Open(ctx, opts)
	require.NoError(t, err)
	reader, err := old.Events()
	require.NoError(t, err)
	form := fmt.Sprintf(`{"id":"frm_1","sessionID":%q,"title":"Probe","fields":[{"key":"q","type":"string","required":true}]}`, old.ID())
	oldPeer.frames <- fmt.Sprintf(`{"id":"created","type":"form.created","data":{"form":%s}}`, form)
	e, err := reader.Next(ctx)
	require.NoError(t, err)
	stale := e.Payload.(agent.InteractionRequestedPayload).Interaction
	close(oldPeer.frames)
	require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(old.Wait(ctx)))
	e, err = reader.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, agent.InteractionClosedPayload{Interaction: stale, Outcome: agent.InteractionExpired, Reason: agent.ErrorReasonSessionTerminated}, e.Payload)
	_, err = reader.Next(ctx)
	require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
	_, err = old.Answer(ctx, stale, agent.FormAnswer{Outcome: agent.FormCancel})
	require.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
	_, p, c := start(t)
	info := &opencode.SessionInfo{ID: old.ID(), Location: opencode.LocationPublicRef{Directory: opts.Cwd}}
	p.snapshot(info, `{"data":[`+form+`]}`)
	o := agent.ResumeOptions{SessionID: old.ID(), OpenOptions: opts}
	s, err := c.Resume(ctx, o)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })
	require.Equal(t, old.ID(), s.ID())
	require.Equal(t, agent.StateRequiresAction, s.Status().State)
	_, err = c.Resume(ctx, o)
	require.ErrorContains(t, err, "session_already_attached")
	events, err := s.Events()
	require.NoError(t, err)
	e, err = events.Next(ctx)
	require.NoError(t, err)
	fresh := e.Payload.(agent.InteractionRequestedPayload).Interaction
	require.NotEqual(t, stale, fresh)
	_, err = s.Answer(ctx, stale, agent.FormAnswer{Outcome: agent.FormCancel})
	require.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
	p.frames <- fmt.Sprintf(`{"id":"created","type":"form.created","data":{"form":%s}}`, form)
	p.frames <- fmt.Sprintf(`{"id":"closed","type":"form.cancelled","data":{"sessionID":%q,"id":"frm_1"}}`, s.ID())
	e, err = events.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, agent.InteractionClosedPayload{Interaction: fresh, Outcome: agent.InteractionCancelled}, e.Payload)
	require.Equal(t, agent.StateIdle, s.Status().State)
}

func TestBusyResumeRechecksPermissions(t *testing.T) {
	ctx, p, c := start(t)
	opts := agent.ResumeOptions{SessionID: "ses_saved", OpenOptions: agent.OpenOptions{Cwd: "/remote", DisableNativeEvents: true}}
	info := &opencode.SessionInfo{ID: opts.SessionID, Location: opencode.LocationPublicRef{Directory: opts.Cwd}}
	p.snapshot(info, `{"data":[]}`)
	// Establish matching permission rules before resuming a busy session.
	first, err := c.Resume(ctx, opts)
	require.NoError(t, err)
	require.NoError(t, first.Close(ctx))
	p.mu.Lock()
	info.Time.Busy = new(3.0)
	snapshot := p.control
	checks := 0
	const independent = `{"id":"independent","sessionID":"ses_saved","action":"external","resources":[]}`
	p.control = func(w http.ResponseWriter, r *http.Request) {
		if path.Base(r.URL.Path) != "permission" {
			snapshot(w, r)
			return
		}
		checks++
		switch checks {
		case 1:
			fmt.Fprint(w, `{"data":[{"id":"work","sessionID":"ses_saved","action":"probe","resources":[]},`+independent+`]}`)
		case 2:
			fmt.Fprint(w, `{"data":[`+independent+`]}`)
		default:
			t.Errorf("unexpected permission check %d", checks)
			w.WriteHeader(http.StatusBadRequest)
		}
	}
	p.mu.Unlock()
	s, err := c.Resume(ctx, opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })
	reader, err := s.Events()
	require.NoError(t, err)
	next := func() agent.Payload {
		t.Helper()
		event, err := reader.Next(ctx)
		require.NoError(t, err)
		return event.Payload
	}
	work := next().(agent.InteractionRequestedPayload)
	external := next().(agent.InteractionRequestedPayload)
	p.frames <- `{"id":"end","type":"session.execution.interrupted","data":{"sessionID":"ses_saved"}}`
	require.Equal(t, agent.InteractionClosedPayload{Interaction: work.Interaction, Outcome: agent.InteractionExpired}, next())
	require.Equal(t, agent.StateRequiresAction, next().(agent.StateUpdatePayload).State)
	p.frames <- `{"id":"independent","type":"permission.replied","data":{"sessionID":"ses_saved","requestID":"independent"}}`
	require.Equal(t, agent.InteractionClosedPayload{Interaction: external.Interaction, Outcome: agent.InteractionAnswered}, next())
	require.Equal(t, agent.StateIdle, s.Status().State)
}

func TestBusyResumeSettlesSentAnswers(t *testing.T) {
	ctx, p, c := start(t)
	opts := agent.ResumeOptions{SessionID: "ses_saved", OpenOptions: agent.OpenOptions{Cwd: "/remote", DisableNativeEvents: true}}
	info := &opencode.SessionInfo{ID: opts.SessionID, Location: opencode.LocationPublicRef{Directory: opts.Cwd}}
	p.snapshot(info, `{"data":[]}`)
	first, err := c.Resume(ctx, opts)
	require.NoError(t, err)
	require.NoError(t, first.Close(ctx))
	info.Time.Busy = new(3.0)
	p.snapshot(info, `{"data":[
		{"sessionID":"ses_saved","id":"accept","title":"Accept","fields":[{"type":"string","key":"q"}]},
		{"sessionID":"ses_saved","id":"cancel","title":"Cancel","fields":[{"type":"string","key":"q"}]},
		{"sessionID":"ses_saved","id":"retry","title":"Retry","fields":[{"type":"string","key":"q"}]}
	]}`)
	p.mu.Lock()
	snapshot := p.control
	var permissions, forms int
	p.control = func(w http.ResponseWriter, r *http.Request) {
		switch path.Base(r.URL.Path) {
		case "permission":
			permissions++
			if permissions > 2 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			fmt.Fprint(w, `{"data":[{"id":"permit","sessionID":"ses_saved","action":"probe","resources":[]},{"id":"independent","sessionID":"ses_saved","action":"external","resources":[]}]}`)
			return
		case "form":
			forms++
			if forms == 4 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
		case "reply", "cancel", "retry":
			w.WriteHeader(http.StatusNoContent)
			return
		}
		snapshot(w, r)
	}
	p.mu.Unlock()
	s, err := c.Resume(ctx, opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })
	reader, err := s.Events()
	require.NoError(t, err)
	next := func() agent.Payload {
		t.Helper()
		e, err := reader.Next(ctx)
		require.NoError(t, err)
		return e.Payload
	}
	request := func() agent.InteractionRef { return next().(agent.InteractionRequestedPayload).Interaction }
	permit, independent := request(), request()
	accept, cancel, retry := request(), request(), request()
	_, err = s.Answer(ctx, permit, agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "once"})
	require.NoError(t, err)
	_, err = s.Answer(ctx, accept, agent.FormAnswer{Outcome: agent.FormAccept, Content: map[string]any{"q": "ok"}})
	require.NoError(t, err)
	_, err = s.Answer(ctx, cancel, agent.FormAnswer{Outcome: agent.FormCancel})
	require.NoError(t, err)
	_, err = s.Answer(ctx, retry, agent.FormAnswer{Outcome: agent.FormCancel})
	require.ErrorContains(t, err, "answer_check_failed")
	p.frames <- `{"id":"end","type":"session.execution.interrupted","data":{"sessionID":"ses_saved"}}`
	require.Equal(t, "permission_check_failed", next().(agent.SessionErrorPayload).Reason)
	require.ElementsMatch(t, []agent.Payload{
		agent.InteractionClosedPayload{Interaction: permit, Outcome: agent.InteractionAnswered},
		agent.InteractionClosedPayload{Interaction: accept, Outcome: agent.InteractionAnswered},
		agent.InteractionClosedPayload{Interaction: cancel, Outcome: agent.InteractionCancelled},
	}, []agent.Payload{next(), next(), next()})
	require.Equal(t, agent.StateRequiresAction, next().(agent.StateUpdatePayload).State)
	_, err = s.Answer(ctx, retry, agent.FormAnswer{Outcome: agent.FormCancel})
	require.NoError(t, err)
	p.frames <- `{"id":"done","type":"permission.replied","data":{"sessionID":"ses_saved","requestID":"independent"}}`
	require.Equal(t, independent, next().(agent.InteractionClosedPayload).Interaction)
	p.frames <- `{"id":"finish","type":"session.execution.succeeded","data":{"sessionID":"ses_saved"}}`
	require.Equal(t, agent.InteractionClosedPayload{Interaction: retry, Outcome: agent.InteractionCancelled}, next())
	require.Equal(t, agent.StateIdle, next().(agent.StateUpdatePayload).State)
}

func TestResumeGuards(t *testing.T) {
	ctx, p, c := start(t)
	o := agent.ResumeOptions{SessionID: "ses_saved", OpenOptions: agent.OpenOptions{Cwd: "/remote"}}
	p.serveControl(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNotFound) })
	_, err := c.Resume(ctx, o)
	require.Equal(t, agent.ErrorNativeRejected, agent.CodeOf(err))
	info := &opencode.SessionInfo{ID: o.SessionID, Location: opencode.LocationPublicRef{Directory: "/elsewhere"}}
	p.snapshot(info, `{"data":[]}`)
	_, err = c.Resume(ctx, o)
	require.ErrorContains(t, err, "session_location_mismatch")
	info.Location.Directory = o.Cwd
	info.Time.Archived = new(1.0)
	o.RequireUnarchived = true
	_, err = c.Resume(ctx, o)
	require.ErrorContains(t, err, agent.ErrorReasonSessionArchived)
	info.Time.Archived = nil
	info.Time.Busy = new(2.0)
	_, err = c.Resume(ctx, o)
	require.ErrorContains(t, err, "session_busy")
	require.Empty(t, p.sessions)
	info.Time.Busy = nil
	o.Config.Model = "magpie/group/worker"
	s, err := c.Resume(ctx, o)
	require.NoError(t, err)
	require.NoError(t, s.Close(ctx))
	info.Time.Busy = new(3.0)
	s, err = c.Resume(ctx, o)
	require.NoError(t, err)
	require.Equal(t, agent.StateUnknown, s.Status().State)
	_, err = s.Interrupt(ctx, agent.InterruptOptions{})
	require.ErrorContains(t, err, "execution_unknown")
	require.NoError(t, s.Close(ctx))
}

func TestResumeCleanupAndInstructionOmission(t *testing.T) {
	ctx, p, c := start(t)
	o := agent.ResumeOptions{SessionID: "ses_saved", OpenOptions: options("rotated")}
	info := &opencode.SessionInfo{ID: o.SessionID, Location: opencode.LocationPublicRef{Directory: o.Cwd}, Model: &opencode.ModelRef{ProviderID: "magpie", ID: "group/worker"}}
	p.snapshot(info, `{"data":[]}`)
	p.mu.Lock()
	p.registered["agentsdk_unowned"] = "other"
	p.failDelete = true
	p.failInstruction = true
	p.mu.Unlock()
	_, err := c.Resume(ctx, o)
	var failure *agent.OpenFailure
	require.ErrorAs(t, err, &failure)
	require.False(t, failure.Released)
	require.ErrorContains(t, err, "mcp_cleanup_failed")
	p.mu.Lock()
	p.failDelete = false
	p.failInstruction = false
	p.instructions[o.SessionID] = "persistent"
	p.mu.Unlock()
	o.AdditionalSystemPrompt = ""
	s, err := c.Resume(ctx, o)
	require.NoError(t, err)
	require.NoError(t, s.Close(ctx))
	require.NoError(t, s.Close(ctx))
	p.mu.Lock()
	defer p.mu.Unlock()
	require.Equal(t, "persistent", p.instructions[o.SessionID])
	require.Equal(t, "other", p.registered["agentsdk_unowned"])
	require.Len(t, p.registered, 2)
}

func TestSlowConsumerIsolated(t *testing.T) {
	ctx, p, c := start(t)
	slow, err := c.Open(ctx, agent.OpenOptions{Cwd: "/remote"})
	require.NoError(t, err)
	fast, err := c.Open(ctx, agent.OpenOptions{Cwd: "/remote", DisableNativeEvents: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = fast.Close(ctx) })
	for i := range 4100 {
		select {
		case p.frames <- fmt.Sprintf(`{"id":"e%d","type":"session.text.delta","data":{"sessionID":%q,"assistantMessageID":"m","delta":"x"}}`, i, slow.ID()):
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	require.Equal(t, agent.ErrorResourceExhausted, agent.CodeOf(slow.Wait(ctx)))
	events, err := fast.Events()
	require.NoError(t, err)
	p.frames <- fmt.Sprintf(`{"id":"run","type":"session.execution.started","data":{"sessionID":%q}}`, fast.ID())
	e, err := events.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, agent.StateRunning, e.Payload.(agent.StateUpdatePayload).State)
}

func TestResumeMergesBufferedEvents(t *testing.T) {
	ctx, p, c := start(t)
	opts := agent.OpenOptions{Cwd: "/remote", DisableNativeEvents: true}
	barrier, err := c.Open(ctx, opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = barrier.Close(ctx) })
	events, err := barrier.Events()
	require.NoError(t, err)
	info := &opencode.SessionInfo{ID: "ses_saved", Location: opencode.LocationPublicRef{Directory: opts.Cwd}}
	info.Time.Updated = 10
	p.snapshot(info, `{"data":[]}`)
	p.mu.Lock()
	snapshot := p.control
	p.children = map[string][]opencode.SessionInfo{
		info.ID: {{ID: "ses_child", ParentID: &info.ID, Location: info.Location}},
	}
	childChecked := false
	permission := `{"id":"perm","sessionID":"ses_saved","action":"probe","resources":["demo"]}`
	p.control = func(w http.ResponseWriter, r *http.Request) {
		if path.Base(r.URL.Path) != "permission" {
			snapshot(w, r)
			return
		}
		if r.URL.Path == "/api/session/ses_child/permission" {
			if childChecked {
				fmt.Fprint(w, `{"data":[]}`)
				return
			}
			childChecked = true
			fmt.Fprint(w, `{"data":[{"id":"perm","sessionID":"ses_child","action":"child","resources":["child"]}]}`)
			return
		}
		p.frames <- `{"id":"child-end","type":"session.execution.failed","data":{"sessionID":"ses_child"}}`
		p.frames <- `{"id":"previous","type":"session.text.delta","created":1,"data":{"sessionID":"ses_saved","assistantMessageID":"older","delta":"history"}}`
		p.frames <- `{"id":"queued","type":"session.inbox.enqueued","created":2,"data":{"sessionID":"ses_saved","inboxID":"queued","item":{"type":"user","payload":{"text":"pending"}}}}`
		p.frames <- `{"id":"old-ask","type":"permission.asked","data":{"id":"perm","sessionID":"ses_saved","action":"old","resources":["old"]}}`
		p.frames <- `{"id":"old-reply","type":"permission.replied","data":{"sessionID":"ses_saved","requestID":"perm"}}`
		p.frames <- `{"id":"asked","type":"permission.asked","data":` + permission + `}`
		for range 2 {
			p.frames <- `{"id":"live","created":11,"type":"session.text.delta","data":{"sessionID":"ses_saved","assistantMessageID":"new","delta":"live"}}`
		}
		p.frames <- fmt.Sprintf(`{"id":"barrier","type":"session.execution.started","data":{"sessionID":%q}}`, barrier.ID())
		_, err := events.Next(ctx)
		assert.NoError(t, err)
		fmt.Fprintf(w, `{"data":[%s]}`, permission)
	}
	p.mu.Unlock()
	s, err := c.Resume(ctx, agent.ResumeOptions{SessionID: info.ID, OpenOptions: opts})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })
	reader, err := s.Events()
	require.NoError(t, err)
	p.frames <- `{"id":"reply","type":"permission.replied","data":{"sessionID":"ses_saved","requestID":"perm"}}`
	e, err := reader.Next(ctx)
	require.NoError(t, err)
	child := e.Payload.(agent.InteractionRequestedPayload)
	require.Equal(t, "child", child.Request.Title)
	require.Equal(t, map[string]any{"opencode": map[string]any{"sessionID": "ses_child", "parentID": info.ID}}, e.Meta)
	e, err = reader.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, agent.InteractionClosedPayload{Interaction: child.Interaction, Outcome: agent.InteractionExpired}, e.Payload)
	e, err = reader.Next(ctx)
	require.NoError(t, err)
	req := e.Payload.(agent.InteractionRequestedPayload)
	require.NotEqual(t, child.Interaction, req.Interaction)
	require.Equal(t, agent.InteractionPermission, req.Request.Kind)
	require.Equal(t, "probe", req.Request.Title)
	e, err = reader.Next(ctx)
	require.NoError(t, err)
	require.IsType(t, agent.MessageChunk{}, e.Payload)
	require.Equal(t, "live", e.Payload.(agent.MessageChunk).Content[0].Text.Text)
	e, err = reader.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, req.Interaction, e.Payload.(agent.InteractionClosedPayload).Interaction)
}

func TestResumeDoesNotRetryUnknownSubmission(t *testing.T) {
	ctx, first, old, _ := controlSession(t)
	var attempts atomic.Int32
	first.serveControl(func(w http.ResponseWriter, r *http.Request) {
		if path.Base(r.URL.Path) == "prompt" {
			attempts.Add(1)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	receipt, err := old.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "once"}}}})
	require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(err))
	require.NotEmpty(t, receipt.Submission)
	require.Empty(t, receipt.Result)
	close(first.frames)
	require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(old.Wait(ctx)))

	_, p, c := start(t)
	info := &opencode.SessionInfo{ID: old.ID(), Location: opencode.LocationPublicRef{Directory: "/remote"}}
	p.snapshot(info, `{"data":[]}`)
	p.mu.Lock()
	snapshot := p.control
	p.control = func(w http.ResponseWriter, r *http.Request) {
		switch path.Base(r.URL.Path) {
		case "prompt":
			attempts.Add(1)
			w.WriteHeader(http.StatusConflict)
		case "message":
			fmt.Fprintf(w, `{"data":[{"type":"user","id":%q,"text":"once"}],"cursor":{}}`, receipt.Submission)
		default:
			snapshot(w, r)
		}
	}
	p.mu.Unlock()
	s, err := c.Resume(ctx, agent.ResumeOptions{SessionID: old.ID(), OpenOptions: agent.OpenOptions{Cwd: "/remote", DisableNativeEvents: true}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })
	reader, err := s.Events()
	require.NoError(t, err)
	p.frames <- fmt.Sprintf(`{"id":"new","type":"session.execution.started","data":{"sessionID":%q}}`, s.ID())
	e, err := reader.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, agent.EventSessionStateUpdate, e.Type())
	require.EqualValues(t, 1, attempts.Load())
}
