package agentpi_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentpi "github.com/zoumo/agent-sdk-go/agent/pi"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/modelcatalogtest"
	"github.com/zoumo/agent-sdk-go/processenv"
)

const piModelsReply = `"success":true,"data":{"models":[` +
	`{"id":"org/native-model","provider":"custom","name":"Native name","label":"Native note","reasoning":true,"thinkingLevelMap":{"xhigh":"high","off":null,"low":"low"}},` +
	`{"id":"plain","provider":"second","reasoning":true}]}`

const (
	piEmptyModelsReply = `"success":true,"data":{"models":[]}`
	piMixedModelsReply = `"success":true,"data":{"models":[{"provider":"custom","id":"partial"},{"provider":"custom","id":"bad\u0000id"}]}`
)

type modelProbePeer struct {
	dir string
}

func newModelProbe(t *testing.T) (*agentpi.Core, modelProbePeer) {
	t.Helper()
	return newModelProbeWithProvider(t, "")
}

func newModelProbeWithProvider(t *testing.T, provider string) (*agentpi.Core, modelProbePeer) {
	t.Helper()
	executable, err := os.Executable()
	require.NoError(t, err)
	peer := modelProbePeer{dir: t.TempDir()}
	core := agentpi.New(agentpi.Config{
		Provider: provider, DisableContextSampling: true,
		Launch: &agentpi.LaunchOptions{
			Executable: executable, Args: []string{"-test.run=^TestPiModelProbePeer$", "--"}, Dir: peer.dir,
			Env: processenv.Declaration{}.WithOverrides("SDK_PI_MODEL_PROBE="+peer.dir, "GORACE=atexit_sleep_ms=0"),
		},
	})
	return core, peer
}

func (peer modelProbePeer) reply(t *testing.T, body string) {
	t.Helper()
	path := filepath.Join(peer.dir, "reply")
	require.NoError(t, os.WriteFile(path+".new", []byte(body), 0o600))
	require.NoError(t, os.Rename(path+".new", path))
}

func (peer modelProbePeer) count(t *testing.T, name string) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(peer.dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	require.NoError(t, err)
	return strings.Count(string(data), "\n")
}

func (peer modelProbePeer) marked(name string) bool {
	info, err := os.Stat(filepath.Join(peer.dir, name))
	return err == nil && info.Size() != 0
}

func TestPiListModelsSelectorsRoundTrip(t *testing.T) {
	for _, test := range []struct {
		name, provider string
		want           []agent.Model
	}{
		{"fixed provider", "alpha", []agent.Model{{ID: "org/shared", Name: "Alpha shared"}}},
		{"fixed provider case", "ALPHA", []agent.Model{{ID: "org/shared", Name: "Alpha shared"}}},
		{"no matching provider", "missing", []agent.Model{}},
		{"unfixed provider", "", []agent.Model{
			{ID: "beta/org/shared", Name: "Beta shared"},
			{ID: "alpha/org/shared", Name: "Alpha shared"},
			{ID: "beta/only-beta", Name: "Beta only"},
			{ID: "openrouter/org/shared", Name: "OpenRouter shared"},
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			core, peer := newModelProbeWithProvider(t, test.provider)
			var additional string
			if test.provider != "" {
				additional = `,{"provider":"alpha/org","id":"shared","name":"Nested provider"},{"provider":"other","id":"filtered\u0000id"}`
			}
			peer.reply(t, `"success":true,"data":{"models":[`+
				`{"provider":"beta","id":"org/shared","name":"Beta shared"},`+
				`{"provider":"alpha","id":"org/shared","name":"Alpha shared"},`+
				`{"provider":"beta","id":"only-beta","name":"Beta only"},`+
				`{"provider":"openrouter","id":"org/shared","name":"OpenRouter shared"}`+additional+`]}`)
			_, err := core.Start(ctx)
			require.NoError(t, err)
			catalog, err := core.ListModels(ctx, agent.ListModelsOptions{})
			require.NoError(t, err)
			require.Equal(t, test.want, catalog.Models)
			require.Equal(t, 1, peer.count(t, "requests"))
			for _, model := range catalog.Models {
				session, err := core.Open(ctx, agent.OpenOptions{Cwd: peer.dir, Config: agent.SessionConfig{Model: model.ID}})
				require.NoError(t, err)
				assert.Equal(t, model.Name, session.ID())
				require.NoError(t, session.Close(ctx))
			}
			assert.Equal(t, 1, peer.count(t, "requests"))
			require.NoError(t, core.Stop(ctx))
		})
	}
}

func TestPiListModelsRejectsUnsafeQualifiedSelectors(t *testing.T) {
	const narrowModel = `{"provider":"alpha","id":"org/shared"}`
	for _, test := range []struct {
		name string
		rows string
	}{
		{"same qualified reference", narrowModel + `,{"provider":"alpha/org","id":"shared"}`},
		{"longer provider with another model", `{"provider":"ALPHA/ORG","id":"other"},` + narrowModel},
		{"case-folded model collision", `{"provider":"alpha","id":"Shared"},{"provider":"alpha","id":"shared"}`},
		{"case-folded provider collision", `{"provider":"alpha","id":"shared"},{"provider":"ALPHA","id":"other"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			core, peer := newModelProbe(t)
			_, err := core.Start(ctx)
			require.NoError(t, err)
			options := agent.ListModelsOptions{}
			unsafe := `"success":true,"data":{"models":[` + test.rows + `]}`
			assertUnavailable := func(options agent.ListModelsOptions) {
				catalog, err := core.ListModels(ctx, options)
				var failure *agent.Error
				require.ErrorAs(t, err, &failure)
				assert.Equal(t, agent.ErrorUnavailable, failure.Code)
				assert.Equal(t, agent.ErrorReasonListModelsUnavailable, failure.Reason)
				assert.Nil(t, catalog.Models)
			}
			peer.reply(t, unsafe)
			assertUnavailable(options)
			peer.reply(t, `"success":true,"data":{"models":[{"provider":"alpha/org","id":"other"}]}`)
			safe, err := core.ListModels(ctx, options)
			require.NoError(t, err)
			require.Equal(t, []agent.Model{{ID: "alpha/org/other"}}, safe.Models)
			peer.reply(t, unsafe)
			assertUnavailable(agent.ListModelsOptions{Refresh: true})
			cached, err := core.ListModels(ctx, options)
			require.NoError(t, err)
			assert.Equal(t, safe, cached)
			assert.Equal(t, 3, peer.count(t, "requests"))
			assert.Equal(t, 3, peer.count(t, "releases"))
			require.NoError(t, core.Stop(ctx))
		})
	}
}

func TestPiListModelsSnapshot(t *testing.T) {
	core, peer := newModelProbe(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	_, err := core.Start(ctx)
	require.NoError(t, err)
	assert.Zero(t, peer.count(t, "requests"))

	options := agent.ListModelsOptions{}
	refresh := agent.ListModelsOptions{Refresh: true}
	peer.reply(t, piModelsReply)
	var lister agent.ModelLister = core
	result, err := lister.ListModels(ctx, options)
	require.NoError(t, err)
	expected := []agent.Model{
		{ID: "custom/org/native-model", Name: "Native name", Description: "Native note", ReasoningEfforts: []agent.ReasoningEffort{{ID: "low"}, {ID: "xhigh"}}},
		{ID: "second/plain"},
	}
	require.Equal(t, expected, result.Models)
	assert.Equal(t, 1, peer.count(t, "releases"))
	result.Models[0].Name = "changed"
	result.Models[0].ReasoningEfforts[0].ID = "changed"

	peer.reply(t, `"success":false,"error":"model registry failed"`)
	_, err = lister.ListModels(ctx, refresh)
	assert.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
	cached, err := lister.ListModels(ctx, options)
	require.NoError(t, err)
	assert.Equal(t, expected, cached.Models)
	assert.Equal(t, 2, peer.count(t, "requests"))
	assert.Equal(t, 2, peer.count(t, "releases"))

	peer.reply(t, piMixedModelsReply)
	modelcatalogtest.CheckRejectedID(t, ctx, core, refresh, "custom/bad\x00id")
	cached, err = lister.ListModels(ctx, options)
	require.NoError(t, err)
	assert.Equal(t, expected, cached.Models)

	peer.reply(t, piEmptyModelsReply)
	result, err = lister.ListModels(ctx, refresh)
	require.NoError(t, err)
	assert.Equal(t, []agent.Model{}, result.Models)
	result, err = lister.ListModels(ctx, options)
	require.NoError(t, err)
	assert.Equal(t, []agent.Model{}, result.Models)
	assert.Equal(t, 4, peer.count(t, "requests"))
	assert.Equal(t, 4, peer.count(t, "releases"))
	require.NoError(t, core.Stop(ctx))

	next, nextPeer := newModelProbe(t)
	nextPeer.reply(t, piModelsReply)
	_, err = next.Start(ctx)
	require.NoError(t, err)
	result, err = next.ListModels(ctx, options)
	require.NoError(t, err)
	assert.Equal(t, expected, result.Models)
	assert.Equal(t, 1, nextPeer.count(t, "requests"))
	require.NoError(t, next.Stop(ctx))
}

func TestPiListModelsRetriesNULModelID(t *testing.T) {
	core, peer := newModelProbe(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	_, err := core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
	peer.reply(t, piMixedModelsReply)
	modelcatalogtest.CheckRejectedID(t, ctx, core, agent.ListModelsOptions{}, "custom/bad\x00id")
	peer.reply(t, piEmptyModelsReply)
	catalog, err := core.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(t, err)
	assert.Equal(t, []agent.Model{}, catalog.Models)
	assert.Equal(t, 2, peer.count(t, "requests"))
	assert.Equal(t, 2, peer.count(t, "releases"))
}

func TestPiListModelsNativeErrors(t *testing.T) {
	for _, test := range []struct {
		name, reply string
		code        agent.ErrorCode
		reason      string
	}{
		{"unknown command", `"success":false,"error":"Unknown command: get_available_models"`, agent.ErrorUnsupported, agent.ErrorReasonListModelsUnsupported},
		{"other command error", `"success":false,"error":"Unknown command: unrelated"`, agent.ErrorUnavailable, agent.ErrorReasonListModelsUnavailable},
		{"missing models", `"success":true,"data":{}`, agent.ErrorUnavailable, agent.ErrorReasonListModelsUnavailable},
		{"null models", `"success":true,"data":{"models":null}`, agent.ErrorUnavailable, agent.ErrorReasonListModelsUnavailable},
		{"missing ID", `"success":true,"data":{"models":[{"provider":"custom","id":"valid"},{"provider":"custom"}]}`, agent.ErrorUnavailable, agent.ErrorReasonListModelsUnavailable},
		{"missing provider", `"success":true,"data":{"models":[{"id":"valid"}]}`, agent.ErrorUnavailable, agent.ErrorReasonListModelsUnavailable},
		{"invalid model", `"success":true,"data":{"models":[{"id":7}]}`, agent.ErrorUnavailable, agent.ErrorReasonListModelsUnavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			core, peer := newModelProbe(t)
			peer.reply(t, test.reply)
			_, err := core.Start(ctx)
			require.NoError(t, err)
			result, err := core.ListModels(ctx, agent.ListModelsOptions{})
			var nativeErr *agent.Error
			require.ErrorAs(t, err, &nativeErr)
			assert.Equal(t, test.code, nativeErr.Code)
			assert.Equal(t, test.reason, nativeErr.Reason)
			assert.Nil(t, result.Models)
			assert.Equal(t, 1, peer.count(t, "releases"))

			peer.reply(t, piEmptyModelsReply)
			result, err = core.ListModels(ctx, agent.ListModelsOptions{})
			require.NoError(t, err)
			assert.Equal(t, []agent.Model{}, result.Models)
			assert.Equal(t, 2, peer.count(t, "requests"))
			require.NoError(t, core.Stop(ctx))
		})
	}

	t.Run("launch failure", func(t *testing.T) {
		ctx := t.Context()
		core := agentpi.New(agentpi.Config{Launch: &agentpi.LaunchOptions{Executable: filepath.Join(t.TempDir(), "missing-pi")}})
		_, err := core.Start(ctx)
		require.NoError(t, err)
		_, err = core.ListModels(ctx, agent.ListModelsOptions{})
		var nativeErr *agent.Error
		require.ErrorAs(t, err, &nativeErr)
		assert.Equal(t, agent.ErrorUnavailable, nativeErr.Code)
		assert.Equal(t, agent.ErrorReasonListModelsUnavailable, nativeErr.Reason)
		require.NoError(t, core.Stop(ctx))
	})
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

func TestPiListModelsConcurrentRefresh(t *testing.T) {
	core, peer := newModelProbe(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	_, err := core.ListModels(ctx, agent.ListModelsOptions{})
	var lifecycle *agent.Error
	require.ErrorAs(t, err, &lifecycle)
	assert.Equal(t, agent.ErrorReasonCoreNotStarted, lifecycle.Reason)
	assert.Zero(t, peer.count(t, "requests"))
	_, err = core.Start(ctx)
	require.NoError(t, err)

	type outcome struct {
		catalog agent.ModelCatalog
		err     error
	}
	refresh := func(ctx context.Context) <-chan outcome {
		result := make(chan outcome, 1)
		go func() {
			catalog, err := core.ListModels(ctx, agent.ListModelsOptions{Refresh: true})
			result <- outcome{catalog, err}
		}()
		return result
	}
	firstCtx, cancelFirst := context.WithCancel(ctx)
	defer cancelFirst()
	first := refresh(firstCtx)
	require.Eventually(t, func() bool { return peer.marked("requests") }, 3*time.Second, 5*time.Millisecond)
	secondCtx := &modelWaitContext{Context: ctx, waiting: make(chan struct{})}
	second := refresh(secondCtx)
	select {
	case <-secondCtx.waiting:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	cancelFirst()
	assert.Equal(t, context.Canceled, (<-first).err)
	require.ErrorAs(t, core.Stop(ctx), &lifecycle)
	assert.Equal(t, agent.ErrorReasonCoreHasOpenSessions, lifecycle.Reason)
	assert.Zero(t, peer.count(t, "releases"))

	peer.reply(t, piModelsReply)
	result := <-second
	require.NoError(t, result.err)
	require.Len(t, result.catalog.Models, 2)
	assert.Equal(t, "custom/org/native-model", result.catalog.Models[0].ID)
	assert.Equal(t, 1, peer.count(t, "requests"))
	assert.Equal(t, 1, peer.count(t, "releases"))
	require.NoError(t, core.Stop(ctx))
	_, err = core.ListModels(ctx, agent.ListModelsOptions{})
	require.ErrorAs(t, err, &lifecycle)
	assert.Equal(t, agent.ErrorReasonCoreStopped, lifecycle.Reason)
}

func TestPiListModelsAbandonedProbeCloses(t *testing.T) {
	core, peer := newModelProbe(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	_, err := core.Start(ctx)
	require.NoError(t, err)

	probe, cancelProbe := context.WithCancel(ctx)
	defer cancelProbe()
	result := make(chan error, 1)
	go func() {
		_, err := core.ListModels(probe, agent.ListModelsOptions{})
		result <- err
	}()
	require.Eventually(t, func() bool { return peer.marked("requests") }, 3*time.Second, 5*time.Millisecond)
	cancelProbe()
	assert.Equal(t, context.Canceled, <-result)
	require.Eventually(t, func() bool { return peer.marked("releases") }, 3*time.Second, 5*time.Millisecond)

	peer.reply(t, piEmptyModelsReply)
	models, err := core.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(t, err)
	assert.Equal(t, []agent.Model{}, models.Models)
	assert.Equal(t, 2, peer.count(t, "requests"))
	assert.Equal(t, 2, peer.count(t, "releases"))
	require.NoError(t, core.Stop(ctx))
}

func TestPiModelProbePeer(t *testing.T) {
	dir := os.Getenv("SDK_PI_MODEL_PROBE")
	if dir == "" {
		return
	}
	os.Exit(serveModelProbe(dir))
}

func serveModelProbe(dir string) int {
	cwd, err := os.Getwd()
	if err != nil || cwd != dir {
		return 10
	}
	wantArgs := []string{
		"-test.run=^TestPiModelProbePeer$", "--", "--mode", "rpc",
		"--no-mcp", "--no-skills", "--no-context-files", "--no-tools", "--no-session",
	}
	if !slices.Equal(os.Args[1:], wantArgs) {
		return serveModelSelection(os.Args[3:])
	}
	input := bufio.NewScanner(os.Stdin)
	if !input.Scan() {
		return 12
	}
	var request map[string]json.RawMessage
	if json.Unmarshal(input.Bytes(), &request) != nil || len(request) != 2 ||
		string(request["type"]) != `"get_available_models"` || len(request["id"]) == 0 {
		return 13
	}
	if err := recordModelProbe(dir, "requests"); err != nil {
		return 14
	}
	extra := make(chan bool, 1)
	go func() { extra <- input.Scan() || input.Err() != nil }()
	for {
		reply, err := os.ReadFile(filepath.Join(dir, "reply"))
		switch {
		case err == nil:
			if _, err := fmt.Fprintf(os.Stdout, "{\"type\":\"response\",\"command\":\"get_available_models\",\"id\":%s,%s}\n", request["id"], reply); err != nil {
				return 15
			}
			if <-extra {
				return 16
			}
		case errors.Is(err, os.ErrNotExist):
			select {
			case more := <-extra:
				if more {
					return 17
				}
			case <-time.After(5 * time.Millisecond):
				continue
			}
		default:
			return 18
		}
		if err := recordModelProbe(dir, "releases"); err != nil {
			return 19
		}
		return 0
	}
}

func serveModelSelection(args []string) int {
	if !slices.Equal(args[:min(2, len(args))], []string{"--mode", "rpc"}) {
		return 20
	}
	var selector string
	switch {
	case len(args) == 4 && args[2] == "--model":
		selector = args[3]
	case len(args) == 6 && args[2] == "--provider" && args[4] == "--model":
		selector = strings.ToLower(args[3]) + "/" + args[5]
	default:
		return 21
	}
	selected := map[string]string{
		"alpha/org/shared":      "Alpha shared",
		"beta/org/shared":       "Beta shared",
		"beta/only-beta":        "Beta only",
		"openrouter/org/shared": "OpenRouter shared",
	}[selector]
	if selected == "" {
		return 22
	}
	input := bufio.NewScanner(os.Stdin)
	if !input.Scan() {
		return 23
	}
	var request struct {
		ID   string `json:"id"`
		Type string `json:"type"`
	}
	if json.Unmarshal(input.Bytes(), &request) != nil || request.ID == "" || request.Type != "get_state" {
		return 24
	}
	if _, err := fmt.Fprintf(os.Stdout, "{\"type\":\"response\",\"command\":\"get_state\",\"id\":%q,\"success\":true,\"data\":{\"sessionId\":%q}}\n", request.ID, selected); err != nil {
		return 25
	}
	if input.Scan() || input.Err() != nil {
		return 26
	}
	return 0
}

func recordModelProbe(dir, name string) error {
	file, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.WriteString("\n")
	return errors.Join(err, file.Close())
}
