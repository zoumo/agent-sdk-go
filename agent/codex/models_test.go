package agentcodex_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/modelcatalogtest"
)

const (
	visibleModel   = `{"id":"catalog-record","model":"org/native-model","displayName":"Native Model","description":"Native description","isDefault":true,"defaultReasoningEffort":"high","supportedReasoningEfforts":[{"reasoningEffort":"high","description":"Native effort"}]}`
	mixedModelPage = `[{"model":"partial"},{"model":"bad\u0000id"}]`
)

type modelPageStep struct {
	cursor string
	reply  string
	block  <-chan struct{}
}

func newModelPeer(t *testing.T, steps ...modelPageStep) (*agentcodex.Core, <-chan string) {
	t.Helper()
	requests := make(chan string, len(steps))
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		conn, err := websocket.Accept(writer, request, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		ctx := request.Context()
		index := 0
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var frame struct {
				ID     json.RawMessage
				Method string
				Params map[string]any
			}
			if !assert.NoError(t, json.Unmarshal(data, &frame)) {
				return
			}
			var reply string
			switch frame.Method {
			case "initialize":
				reply = `"result":{"userAgent":"synthetic","codexHome":"/synthetic","platformFamily":"unix","platformOs":"linux"}`
			case "initialized":
				continue
			case "model/list":
				if !assert.Less(t, index, len(steps), "unexpected extra model/list") {
					return
				}
				step := steps[index]
				index++
				params := map[string]any{"includeHidden": false, "limit": float64(100)}
				if step.cursor != "" {
					params["cursor"] = step.cursor
				}
				assert.Equal(t, params, frame.Params)
				requests <- step.cursor
				if step.block != nil {
					select {
					case <-step.block:
					case <-ctx.Done():
						return
					}
				}
				reply = step.reply
			default:
				t.Errorf("unexpected RPC %q", frame.Method)
				return
			}
			if conn.Write(ctx, websocket.MessageText, fmt.Appendf(nil, `{"id":%s,%s}`, frame.ID, reply)) != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)
	core := agentcodex.New(agentcodex.Config{Connect: agentcodex.Endpoint("ws" + strings.TrimPrefix(server.URL, "http"))})
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
	return core, requests
}

func modelPage(data, next string) string {
	return `"result":{"data":` + data + `,"nextCursor":` + next + `}`
}

func TestCoreListModelsPagesAndSnapshot(t *testing.T) {
	core, requests := newModelPeer(t,
		modelPageStep{reply: modelPage(`[`+visibleModel+`,{"model":"hidden\u0000id","hidden":true}]`, `"next"`)},
		modelPageStep{cursor: "next", reply: modelPage(`[`+visibleModel+`,{"model":"second","displayName":"Second"}]`, "null")},
		modelPageStep{reply: modelPage(`[{"model":"partial"}]`, `"fails"`)},
		modelPageStep{cursor: "fails", reply: `"error":{"code":-32601,"message":"native details"}`},
		modelPageStep{reply: modelPage(mixedModelPage, "null")},
		modelPageStep{reply: modelPage("[]", "null")},
	)
	ctx := t.Context()
	_, err := core.Start(ctx)
	require.NoError(t, err)

	var lister agent.ModelLister = core
	expected := agent.ModelCatalog{Models: []agent.Model{
		{
			ID: "org/native-model", Name: "Native Model", Description: "Native description", IsDefault: true,
			DefaultReasoningEffort: "high", ReasoningEfforts: []agent.ReasoningEffort{{ID: "high", Description: "Native effort"}},
		},
		{ID: "second", Name: "Second"},
	}}
	result, err := lister.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(t, err)
	require.Equal(t, expected, result)
	assert.NoError(t, (agent.SessionConfig{Model: result.Models[0].ID}).Validate())
	require.Len(t, requests, 2)
	result.Models[0].Name = "changed"
	result.Models[0].ReasoningEfforts[0].ID = "changed"

	failed, err := lister.ListModels(ctx, agent.ListModelsOptions{Refresh: true})
	require.Error(t, err)
	assert.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
	assert.NotContains(t, err.Error(), "native details")
	assert.Nil(t, failed.Models)
	cached, err := lister.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(t, err)
	assert.Equal(t, expected, cached)
	require.Len(t, requests, 4)

	modelcatalogtest.CheckRejectedID(t, ctx, core, agent.ListModelsOptions{Refresh: true}, "bad\x00id")
	cached, err = lister.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(t, err)
	assert.Equal(t, expected, cached)

	empty, err := lister.ListModels(ctx, agent.ListModelsOptions{Refresh: true})
	require.NoError(t, err)
	assert.Equal(t, []agent.Model{}, empty.Models)
	empty, err = lister.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(t, err)
	assert.Equal(t, []agent.Model{}, empty.Models)
	require.Len(t, requests, 6)

	other, otherRequests := newModelPeer(t, modelPageStep{reply: modelPage(`[{"model":"isolated"}]`, "null")})
	_, err = other.Start(ctx)
	require.NoError(t, err)
	result, err = other.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(t, err)
	assert.Equal(t, []agent.Model{{ID: "isolated"}}, result.Models)
	assert.Len(t, otherRequests, 1)
}

func TestCoreListModelsRetriesNULModelID(t *testing.T) {
	core, requests := newModelPeer(t,
		modelPageStep{reply: modelPage(mixedModelPage, "null")},
		modelPageStep{reply: modelPage("[]", "null")},
	)
	ctx := t.Context()
	_, err := core.Start(ctx)
	require.NoError(t, err)
	modelcatalogtest.CheckRejectedID(t, ctx, core, agent.ListModelsOptions{}, "bad\x00id")
	catalog, err := core.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(t, err)
	assert.Equal(t, []agent.Model{}, catalog.Models)
	assert.Len(t, requests, 2)
}

func TestCoreListModelsRejectsIncompleteCatalogs(t *testing.T) {
	for _, test := range []struct {
		name   string
		code   agent.ErrorCode
		failed []modelPageStep
	}{
		{"unsupported", agent.ErrorUnsupported, []modelPageStep{{reply: `"error":{"code":-32601,"message":"missing"}`}}},
		{"unknown variant", agent.ErrorUnsupported, []modelPageStep{{reply: `"error":{"code":-32600,"message":"Invalid request: unknown variant ` + "`model/list`" + `, expected a supported method"}`}}},
		{"native rejection", agent.ErrorUnavailable, []modelPageStep{{reply: `"error":{"code":-32000,"message":"unavailable"}`}}},
		{"missing array", agent.ErrorUnavailable, []modelPageStep{{reply: `"result":{}`}}},
		{"null array", agent.ErrorUnavailable, []modelPageStep{{reply: modelPage("null", "null")}}},
		{"invalid row", agent.ErrorUnavailable, []modelPageStep{{reply: modelPage(`[{"id":"not-a-selector"}]`, "null")}}},
		{"invalid effort", agent.ErrorUnavailable, []modelPageStep{{reply: modelPage(`[{"model":"m","supportedReasoningEfforts":[{}]}]`, "null")}}},
		{"invalid cursor", agent.ErrorUnavailable, []modelPageStep{{reply: modelPage("[]", "false")}}},
		{"empty cursor", agent.ErrorUnavailable, []modelPageStep{{reply: modelPage("[]", `""`)}}},
		{"cursor cycle", agent.ErrorUnavailable, []modelPageStep{
			{reply: modelPage("[]", `"same"`)},
			{cursor: "same", reply: modelPage("[]", `"same"`)},
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			steps := slices.Clone(test.failed)
			steps = append(steps, modelPageStep{reply: modelPage("[]", "null")})
			core, requests := newModelPeer(t, steps...)
			ctx := t.Context()
			_, err := core.Start(ctx)
			require.NoError(t, err)
			catalog, err := core.ListModels(ctx, agent.ListModelsOptions{})
			assert.Equal(t, test.code, agent.CodeOf(err))
			assert.Nil(t, catalog.Models)
			catalog, err = core.ListModels(ctx, agent.ListModelsOptions{})
			require.NoError(t, err)
			assert.Equal(t, []agent.Model{}, catalog.Models)
			assert.Len(t, requests, len(steps))
		})
	}
}

type modelWaitContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (ctx *modelWaitContext) Done() <-chan struct{} {
	ctx.once.Do(func() { close(ctx.waiting) })
	return ctx.Context.Done()
}

func TestCoreListModelsConcurrentRefreshAndStop(t *testing.T) {
	gate := make(chan struct{})
	core, requests := newModelPeer(t,
		modelPageStep{reply: modelPage("[]", "null")},
		modelPageStep{block: gate, reply: modelPage(`[`+visibleModel+`]`, "null")},
	)
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := core.ListModels(ctx, agent.ListModelsOptions{})
	var lifecycle *agent.Error
	require.ErrorAs(t, err, &lifecycle)
	assert.Equal(t, agent.ErrorReasonCoreNotStarted, lifecycle.Reason)
	assert.Empty(t, requests)
	_, err = core.Start(ctx)
	require.NoError(t, err)
	_, err = core.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(t, err)
	require.Len(t, requests, 1)
	<-requests

	type outcome struct {
		catalog agent.ModelCatalog
		err     error
	}
	refresh := func(ctx context.Context) <-chan outcome {
		done := make(chan outcome, 1)
		go func() {
			catalog, err := core.ListModels(ctx, agent.ListModelsOptions{Refresh: true})
			done <- outcome{catalog, err}
		}()
		return done
	}
	leaderCtx, cancelLeader := context.WithCancel(ctx)
	defer cancelLeader()
	leader := refresh(leaderCtx)
	select {
	case <-requests:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	followerCtx := &modelWaitContext{Context: ctx, waiting: make(chan struct{})}
	follower := refresh(followerCtx)
	awaitSignal(t, followerCtx.waiting, "second refresh waiter")
	cancelLeader()
	require.ErrorIs(t, (<-leader).err, context.Canceled)
	err = core.Stop(ctx)
	require.ErrorAs(t, err, &lifecycle)
	assert.Equal(t, agent.ErrorReasonCoreHasOpenSessions, lifecycle.Reason)
	cached, err := core.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(t, err)
	assert.Empty(t, cached.Models)

	release()
	result := <-follower
	require.NoError(t, result.err)
	require.Len(t, result.catalog.Models, 1)
	assert.Equal(t, "org/native-model", result.catalog.Models[0].ID)
	cached, err = core.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(t, err)
	assert.Equal(t, result.catalog, cached)
	assert.Empty(t, requests)
	require.NoError(t, core.Stop(ctx))
	_, err = core.ListModels(ctx, agent.ListModelsOptions{})
	require.ErrorAs(t, err, &lifecycle)
	assert.Equal(t, agent.ErrorReasonCoreStopped, lifecycle.Reason)
}
