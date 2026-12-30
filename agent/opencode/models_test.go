package agentopencode_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/opencode"
	"github.com/zoumo/agent-sdk-go/client/opencode"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/modelcatalogtest"
)

const modelListResponse = `{"location":{"directory":"/effective"},"data":[
  {"providerID":"configured","id":"org/chat","modelID":"upstream-name","name":"Configured Chat","enabled":true,
   "variants":[{"id":"low"},{"id":"high","extra":"ignored"}],
   "experimental":{"defaultVariant":"high"}},
  {"providerID":"other","id":"org/chat","name":"Other Chat","enabled":true,"variants":[{"id":"custom"}]},
  {"providerID":"configured","id":"disabled\u0000id","enabled":false},
  {"providerID":"configured","id":"image\u0000id","type":"image","enabled":true}
]}`

const (
	defaultModelResponse = `{"location":{"directory":"/effective"},"data":{"providerID":"configured","id":"org/chat"}}`
	emptyModelResponse   = `{"location":{"directory":"/effective"},"data":[]}`
	mixedModelResponse   = `{"location":{"directory":"/effective"},"data":[{"providerID":"configured","id":"partial","enabled":true},{"providerID":"configured","id":"bad\u0000id","enabled":true}]}`
)

func requireModelError(test *testing.T, err error, code agent.ErrorCode, reason string) {
	test.Helper()
	var failure *agent.Error
	require.ErrorAs(test, err, &failure)
	require.Equal(test, code, failure.Code)
	require.Equal(test, reason, failure.Reason)
}

func modelEndpoint(test *testing.T, handler http.HandlerFunc) *agentopencode.ConnectOptions {
	test.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if !assert.Equal(test, http.MethodGet, request.Method) {
			writer.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch request.URL.Path {
		case "/api/info":
			writer.Header().Set("Content-Type", "application/json")
			fmt.Fprint(writer, `{"version":"2.6.4"}`)
		case "/api/event":
			writer.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(writer, "data: {\"id\":\"connected\",\"type\":\"server.connected\",\"data\":{}}\n\n")
			writer.(http.Flusher).Flush()
			<-request.Context().Done()
		case "/api/model", "/api/model/default":
			assert.Empty(test, request.URL.RawQuery)
			assert.Equal(test, "application/json", request.Header.Get("Accept"))
			writer.Header().Set("Content-Type", "application/json")
			handler(writer, request)
		default:
			assert.Fail(test, "unexpected request", "%s", request.URL.Path)
			http.NotFound(writer, request)
		}
	}))
	test.Cleanup(server.Close)
	return agentopencode.Endpoint(server.URL)
}

func TestListModelsSnapshot(test *testing.T) {
	var listings atomic.Int32
	var defaults atomic.Int32
	endpoint := modelEndpoint(test, func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/api/model/default" {
			defaults.Add(1)
			fmt.Fprint(writer, defaultModelResponse)
			return
		}
		switch listings.Add(1) {
		case 1:
			fmt.Fprint(writer, modelListResponse)
		case 2:
			writer.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(writer, "private server diagnostic")
		case 3:
			fmt.Fprint(writer, mixedModelResponse)
		default:
			fmt.Fprint(writer, emptyModelResponse)
		}
	})
	ctx := test.Context()
	core := agentopencode.New(agentopencode.Config{Connect: endpoint})
	test.Cleanup(func() { _ = core.Stop(context.Background()) })
	_, err := core.ListModels(ctx, agent.ListModelsOptions{})
	requireModelError(test, err, agent.ErrorFailedPrecondition, agent.ErrorReasonCoreNotStarted)
	_, err = core.Start(ctx)
	require.NoError(test, err)
	require.Zero(test, listings.Load())

	expected := []agent.Model{
		{
			ID: "configured/org/chat", Name: "Configured Chat", IsDefault: true,
			ReasoningEfforts: []agent.ReasoningEffort{{ID: "low"}, {ID: "high"}}, DefaultReasoningEffort: "high",
		},
		{ID: "other/org/chat", Name: "Other Chat", ReasoningEfforts: []agent.ReasoningEffort{{ID: "custom"}}},
	}
	snapshot, err := core.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(test, err)
	require.Equal(test, expected, snapshot.Models)
	assert.NoError(test, (agent.SessionConfig{Model: snapshot.Models[0].ID}).Validate())
	snapshot.Models[0].ID = "caller edit"
	snapshot.Models[0].ReasoningEfforts[0].ID = "caller edit"
	snapshot, err = core.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(test, err)
	require.Equal(test, expected, snapshot.Models)
	require.EqualValues(test, 1, listings.Load())

	_, err = core.ListModels(ctx, agent.ListModelsOptions{Refresh: true})
	requireModelError(test, err, agent.ErrorUnavailable, agent.ErrorReasonListModelsUnavailable)
	require.NotContains(test, err.Error(), "private server diagnostic")
	snapshot, err = core.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(test, err)
	require.Equal(test, expected, snapshot.Models)
	require.EqualValues(test, 2, listings.Load())

	modelcatalogtest.CheckRejectedID(test, ctx, core, agent.ListModelsOptions{Refresh: true}, "configured/bad\x00id")
	snapshot, err = core.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(test, err)
	assert.Equal(test, expected, snapshot.Models)

	snapshot, err = core.ListModels(ctx, agent.ListModelsOptions{Refresh: true})
	require.NoError(test, err)
	require.Equal(test, []agent.Model{}, snapshot.Models)
	snapshot, err = core.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(test, err)
	require.Equal(test, []agent.Model{}, snapshot.Models)
	require.EqualValues(test, 4, listings.Load())
	require.EqualValues(test, 2, defaults.Load())
	require.NoError(test, core.Stop(ctx))
	_, err = core.ListModels(ctx, agent.ListModelsOptions{})
	requireModelError(test, err, agent.ErrorClosed, agent.ErrorReasonCoreStopped)

	replacement := agentopencode.New(agentopencode.Config{Connect: endpoint})
	test.Cleanup(func() { _ = replacement.Stop(context.Background()) })
	_, err = replacement.Start(ctx)
	require.NoError(test, err)
	_, err = replacement.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(test, err)
	require.EqualValues(test, 5, listings.Load())
}

func TestListModelsRetriesNULModelID(test *testing.T) {
	var listings atomic.Int32
	endpoint := modelEndpoint(test, func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/api/model/default" {
			fmt.Fprint(writer, defaultModelResponse)
			return
		}
		if listings.Add(1) == 1 {
			fmt.Fprint(writer, mixedModelResponse)
			return
		}
		fmt.Fprint(writer, emptyModelResponse)
	})
	ctx := test.Context()
	core := agentopencode.New(agentopencode.Config{Connect: endpoint})
	test.Cleanup(func() { assert.NoError(test, core.Stop(context.Background())) })
	_, err := core.Start(ctx)
	require.NoError(test, err)
	modelcatalogtest.CheckRejectedID(test, ctx, core, agent.ListModelsOptions{}, "configured/bad\x00id")
	catalog, err := core.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(test, err)
	assert.Equal(test, []agent.Model{}, catalog.Models)
	assert.EqualValues(test, 2, listings.Load())
}

func TestListModelsResponseErrors(test *testing.T) {
	for _, scenario := range []struct {
		name   string
		status int
		body   string
		reason string
		code   agent.ErrorCode
	}{
		{name: "ambiguous not found", status: http.StatusNotFound, reason: agent.ErrorReasonListModelsUnavailable, code: agent.ErrorUnavailable},
		{name: "unsupported method", status: http.StatusMethodNotAllowed, reason: agent.ErrorReasonListModelsUnsupported, code: agent.ErrorUnsupported},
		{name: "not implemented", status: http.StatusNotImplemented, reason: agent.ErrorReasonListModelsUnsupported, code: agent.ErrorUnsupported},
		{name: "access rejected", status: http.StatusUnauthorized, reason: agent.ErrorReasonListModelsUnavailable, code: agent.ErrorUnavailable},
		{name: "legacy response", body: `{"providers":[]}`, reason: agent.ErrorReasonListModelsUnavailable, code: agent.ErrorUnavailable},
		{name: "null catalog", body: `{"location":{"directory":"/effective"},"data":null}`, reason: agent.ErrorReasonListModelsUnavailable, code: agent.ErrorUnavailable},
		{name: "missing identity", body: `{"location":{"directory":"/effective"},"data":[{"providerID":"configured","enabled":true}]}`, reason: agent.ErrorReasonListModelsUnavailable, code: agent.ErrorUnavailable},
	} {
		test.Run(scenario.name, func(test *testing.T) {
			endpoint := modelEndpoint(test, func(writer http.ResponseWriter, request *http.Request) {
				assert.Equal(test, "/api/model", request.URL.Path)
				if scenario.status != 0 {
					writer.WriteHeader(scenario.status)
				}
				fmt.Fprint(writer, scenario.body)
			})
			core := agentopencode.New(agentopencode.Config{Connect: endpoint})
			test.Cleanup(func() { _ = core.Stop(context.Background()) })
			_, err := core.Start(test.Context())
			require.NoError(test, err)
			_, err = core.ListModels(test.Context(), agent.ListModelsOptions{})
			requireModelError(test, err, scenario.code, scenario.reason)
		})
	}
}

func TestListModelsLocationNotFound(test *testing.T) {
	for _, failedRoute := range []string{"/api/model", "/api/model/default"} {
		test.Run(failedRoute, func(test *testing.T) {
			var missingLocation atomic.Bool
			missingLocation.Store(true)
			endpoint := modelEndpoint(test, func(writer http.ResponseWriter, request *http.Request) {
				if request.URL.Path == failedRoute && missingLocation.Load() {
					writer.WriteHeader(http.StatusNotFound)
					fmt.Fprint(writer, `{"_tag":"LocationNotFoundError","location":{"directory":"/effective"},"message":"location no longer exists"}`)
					return
				}
				if request.URL.Path == "/api/model/default" {
					fmt.Fprint(writer, defaultModelResponse)
					return
				}
				fmt.Fprint(writer, modelListResponse)
			})
			core := agentopencode.New(agentopencode.Config{Connect: endpoint})
			test.Cleanup(func() { _ = core.Stop(context.Background()) })
			ctx := test.Context()
			_, err := core.Start(ctx)
			require.NoError(test, err)

			catalog, err := core.ListModels(ctx, agent.ListModelsOptions{})
			requireModelError(test, err, agent.ErrorUnavailable, agent.ErrorReasonListModelsUnavailable)
			require.Equal(test, agent.ModelCatalog{}, catalog)
			require.NotContains(test, err.Error(), "location no longer exists")

			missingLocation.Store(false)
			snapshot, err := core.ListModels(ctx, agent.ListModelsOptions{})
			require.NoError(test, err)
			require.Len(test, snapshot.Models, 2)
			require.True(test, snapshot.Models[0].IsDefault)

			missingLocation.Store(true)
			catalog, err = core.ListModels(ctx, agent.ListModelsOptions{Refresh: true})
			requireModelError(test, err, agent.ErrorUnavailable, agent.ErrorReasonListModelsUnavailable)
			require.Equal(test, agent.ModelCatalog{}, catalog)
			catalog, err = core.ListModels(ctx, agent.ListModelsOptions{})
			require.NoError(test, err)
			require.Equal(test, snapshot, catalog)
		})
	}
}

func TestListModelsLocationMismatch(test *testing.T) {
	for _, scenario := range []struct {
		name    string
		refresh bool
	}{
		{name: "cold lookup"},
		{name: "refresh", refresh: true},
	} {
		test.Run(scenario.name, func(test *testing.T) {
			var listings, defaults atomic.Int32
			mismatchCall := int32(1)
			if scenario.refresh {
				mismatchCall = 2
			}
			endpoint := modelEndpoint(test, func(writer http.ResponseWriter, request *http.Request) {
				if request.URL.Path == "/api/model/default" {
					if defaults.Add(1) == mismatchCall {
						fmt.Fprint(writer, `{"location":{"directory":"/other"},"data":{"providerID":"other","id":"org/chat"}}`)
						return
					}
					fmt.Fprint(writer, defaultModelResponse)
					return
				}
				listings.Add(1)
				fmt.Fprint(writer, modelListResponse)
			})
			core := agentopencode.New(agentopencode.Config{Connect: endpoint})
			test.Cleanup(func() { _ = core.Stop(context.Background()) })
			ctx := test.Context()
			_, err := core.Start(ctx)
			require.NoError(test, err)

			var previous agent.ModelCatalog
			if scenario.refresh {
				previous, err = core.ListModels(ctx, agent.ListModelsOptions{})
				require.NoError(test, err)
				require.Len(test, previous.Models, 2)
				require.True(test, previous.Models[0].IsDefault)
				require.False(test, previous.Models[1].IsDefault)
			}

			catalog, err := core.ListModels(ctx, agent.ListModelsOptions{Refresh: scenario.refresh})
			var failure *agent.Error
			if assert.ErrorAs(test, err, &failure) {
				assert.Equal(test, agent.ErrorUnavailable, failure.Code)
				assert.Equal(test, agent.ErrorReasonListModelsUnavailable, failure.Reason)
			}
			assert.ErrorIs(test, err, opencode.ErrProtocol)
			assert.Empty(test, catalog.Models, "a mismatched read must not return a catalog")

			catalog, err = core.ListModels(ctx, agent.ListModelsOptions{})
			require.NoError(test, err)
			require.Len(test, catalog.Models, 2)
			assert.True(test, catalog.Models[0].IsDefault)
			assert.False(test, catalog.Models[1].IsDefault)
			if scenario.refresh {
				assert.Equal(test, previous, catalog)
			}
			assert.EqualValues(test, 2, listings.Load())
			assert.EqualValues(test, 2, defaults.Load())
		})
	}
}

func TestListModelsWithoutDefault(test *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusMethodNotAllowed, http.StatusNotImplemented} {
		test.Run(http.StatusText(status), func(test *testing.T) {
			endpoint := modelEndpoint(test, func(writer http.ResponseWriter, request *http.Request) {
				if request.URL.Path == "/api/model/default" {
					writer.WriteHeader(status)
					fmt.Fprint(writer, `{"location":{"directory":"/effective"},"data":null}`)
					return
				}
				fmt.Fprint(writer, modelListResponse)
			})
			core := agentopencode.New(agentopencode.Config{Connect: endpoint})
			test.Cleanup(func() { _ = core.Stop(context.Background()) })
			_, err := core.Start(test.Context())
			require.NoError(test, err)
			snapshot, err := core.ListModels(test.Context(), agent.ListModelsOptions{})
			require.NoError(test, err)
			require.Len(test, snapshot.Models, 2)
			require.False(test, snapshot.Models[0].IsDefault)
			require.False(test, snapshot.Models[1].IsDefault)
		})
	}
}

func TestListModelsCanceledProbeReleasesConnection(test *testing.T) {
	entered, exited := make(chan struct{}), make(chan struct{})
	endpoint := modelEndpoint(test, func(writer http.ResponseWriter, request *http.Request) {
		close(entered)
		<-request.Context().Done()
		close(exited)
	})
	core := agentopencode.New(agentopencode.Config{Connect: endpoint})
	test.Cleanup(func() { _ = core.Stop(context.Background()) })
	ctx, timeout := context.WithTimeout(test.Context(), 5*time.Second)
	defer timeout()
	_, err := core.Start(ctx)
	require.NoError(test, err)
	probeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := core.ListModels(probeCtx, agent.ListModelsOptions{})
		result <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		test.Fatal(ctx.Err())
	}
	require.Equal(test, agent.ErrorFailedPrecondition, agent.CodeOf(core.Stop(ctx)))
	cancel()
	require.ErrorIs(test, <-result, context.Canceled)
	select {
	case <-exited:
	case <-ctx.Done():
		test.Fatal(ctx.Err())
	}
	require.Eventually(test, func() bool { return core.Stop(ctx) == nil }, time.Second, time.Millisecond)
	require.NoError(test, core.Wait(ctx))
}

func TestListModelsUsesLaunchedServer(test *testing.T) {
	core, directory := launchPeer(test, "models")
	_, err := core.Start(test.Context())
	require.NoError(test, err)
	snapshot, err := core.ListModels(test.Context(), agent.ListModelsOptions{})
	require.NoError(test, err)
	require.Len(test, snapshot.Models, 2)
	require.True(test, snapshot.Models[0].IsDefault)
	require.NoError(test, core.Stop(test.Context()))
	require.FileExists(test, filepath.Join(directory, "stopped"))
}
