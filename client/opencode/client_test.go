package opencode_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/opencode"
)

func connect(t *testing.T, options opencode.ConnectOptions) *opencode.Client {
	t.Helper()
	client, err := opencode.New(options)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, client.Close()) })
	return client
}

const connected = "data: {\"id\":\"evt_1\",\"type\":\"server.connected\",\"data\":{}}\n\n"

func TestStalledStreamAllowsControl(t *testing.T) {
	stopped := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		assert.True(t, ok)
		assert.Equal(t, "opencode", user)
		assert.Equal(t, "test", password)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		switch r.Method + " " + r.URL.Path {
		case "GET /api/event":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, connected)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			close(stopped)
		case "POST /api/session":
			b, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			assert.JSONEq(t, `{"location":{"directory":"/remote"},"model":{"providerID":"magpie","id":"group/worker"}}`, string(b))
			fmt.Fprint(w, `{"data":{"id":"ses_a","location":{"directory":"/remote"}}}`)
		case "GET /api/session/ses_a":
			fmt.Fprint(w, `{"data":{"id":"ses_a","location":{"directory":"/remote"},"time":{"created":1797654321123}}}`)
		case "POST /api/session/ses_a/prompt":
			b, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			assert.JSONEq(t, `{"text":"hello","delivery":"steer","id":"msg_a"}`, string(b))
			fmt.Fprint(w, `{"data":{"id":"msg_a","sessionID":"ses_a","delivery":"steer","type":"user"}}`)
		case "POST /api/session/ses_a/interrupt":
			fmt.Fprint(w, `{"interrupted":true}`)
		case "POST /api/session/ses_a/permission/per_a/reply":
			b, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			assert.JSONEq(t, `{"decision":"once"}`, string(b))
			w.WriteHeader(http.StatusNoContent)
		case "POST /api/session/ses_a/form/frm_a/reply":
			b, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			assert.JSONEq(t, `{"answer":{"name":"Ada"}}`, string(b))
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	client := connect(t, opencode.ConnectOptions{URL: server.URL, Password: "test", MaxConnsPerHost: 1, Timeout: 3 * time.Second})
	ctx := t.Context()
	stream, err := client.Subscribe(ctx)
	require.NoError(t, err)
	session, err := client.CreateSession(ctx, &opencode.SessionCreateRequest{
		Location: &opencode.LocationPublicRef{Directory: "/remote"}, Model: &opencode.ModelRef{ProviderID: "magpie", ID: "group/worker"},
	})
	require.NoError(t, err)
	saved, err := client.GetSession(ctx, session.ID)
	require.NoError(t, err)
	assert.Equal(t, session.Location, saved.Location)
	assert.InDelta(t, 1797654321123, saved.Time.Created, 0)
	id := "msg_a"
	delivery := opencode.SessionInboxDeliverySteer
	item, err := client.Prompt(ctx, session.ID, &opencode.SessionPromptRequest{ID: &id, Text: "hello", Delivery: &delivery})
	require.NoError(t, err)
	assert.Equal(t, id, item.ID)
	interrupted, err := client.Interrupt(ctx, session.ID)
	require.NoError(t, err)
	assert.True(t, interrupted)
	require.NoError(t, client.ReplyPermission(ctx, session.ID, "per_a", &opencode.SessionPermissionReplyRequest{Decision: "once"}))
	var value opencode.FormValue
	require.NoError(t, value.FromFormValue0("Ada"))
	require.NoError(t, client.ReplyForm(ctx, session.ID, "frm_a", &opencode.FormReply{Answer: opencode.FormAnswer{"name": value}}))
	require.NoError(t, client.Close())
	require.NoError(t, client.Close())
	_, err = stream.Recv()
	require.ErrorIs(t, err, opencode.ErrClosed)
	_, err = client.Info(ctx)
	require.ErrorIs(t, err, opencode.ErrClosed)
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("SSE still open")
	}
}

func TestEventFidelityAndDisconnect(t *testing.T) {
	for _, tc := range []struct {
		name, tail string
		want       error
	}{
		{"EOF", "", io.EOF},
		{"partial frame", `data: {"id":"evt_3","type":"x","data":{}}`, io.ErrUnexpectedEOF},
		{"malformed", "data: invalid\n\n", opencode.ErrProtocol},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
				fmt.Fprint(w, connected, ": ping\r\n\r\ndata: {\"id\":\"evt_2\",\"type\":\"future\",\r\ndata:\"durable\":{\"aggregateID\":\"ses_a\",\"seq\":0},\"data\":{\"delta\":\"你好\"},\"extra\":true}\r\n\r\n", tc.tail)
			}))
			t.Cleanup(server.Close)
			stream, err := connect(t, opencode.ConnectOptions{URL: server.URL}).Subscribe(t.Context())
			require.NoError(t, err)
			require.Equal(t, "evt_1", stream.Connected.ID)
			e, err := stream.Recv()
			require.NoError(t, err)
			require.Equal(t, "future", e.Type)
			require.NotNil(t, e.Durable)
			assert.Equal(t, "ses_a", e.Durable.AggregateID)
			assert.JSONEq(t, `{"delta":"你好"}`, string(e.Data))
			assert.Contains(t, string(e.Raw), `"extra":true`)
			_, err = stream.Recv()
			require.ErrorIs(t, err, tc.want)
		})
	}
}

func TestOriginAndTLS(t *testing.T) {
	for _, origin := range []string{"http://example.com", "https://user:secret@example.com", "https://example.com/api", "https://example.com?token=secret", "https://example.com#secret", "file:///tmp"} {
		_, err := opencode.New(opencode.ConnectOptions{URL: origin})
		require.ErrorIs(t, err, opencode.ErrRequest)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"version":"2.6.4"}`)
	}))
	t.Cleanup(server.Close)
	_, err := connect(t, opencode.ConnectOptions{URL: server.URL}).Info(t.Context())
	require.ErrorIs(t, err, opencode.ErrTransport)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	config := &tls.Config{RootCAs: roots}
	client := connect(t, opencode.ConnectOptions{URL: server.URL, TLSConfig: config})
	config.ServerName = "wrong.example"
	info, err := client.Info(t.Context())
	require.NoError(t, err)
	require.Equal(t, "2.6.4", info.Version)
}

func TestRejectResponses(t *testing.T) {
	for _, tc := range []struct {
		name, media, body string
		status            int
	}{
		{"redirect", "text/html", "secret", 307},
		{"retryable", "application/json", `{"error":"secret"}`, 503},
		{"html", "text/html", `{"version":"secret"}`, 200},
		{"bad JSON", "application/json", "secret", 200},
		{"trailing JSON", "application/json", `{"version":"secret"}{}`, 200},
		{"empty", "application/json", "null", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", tc.media)
				w.Header().Set("Location", "/secret")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			t.Cleanup(server.Close)
			client := connect(t, opencode.ConnectOptions{URL: server.URL, Password: "secret"})
			_, err := client.Prompt(t.Context(), "ses_a", &opencode.SessionPromptRequest{Text: "secret"})
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "secret")
			assert.EqualValues(t, 1, calls.Load())
			if tc.status == 200 {
				require.ErrorIs(t, err, opencode.ErrProtocol)
			} else {
				var status *opencode.HTTPError
				require.ErrorAs(t, err, &status)
				assert.Equal(t, tc.status, status.StatusCode)
			}
		})
	}
}

func TestCancelStream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, connected)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	client := connect(t, opencode.ConnectOptions{URL: server.URL, MaxConnsPerHost: 1})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stream, err := client.Subscribe(ctx)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { _, err := stream.Recv(); done <- err }()
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(3 * time.Second):
		t.Fatal("Recv blocked")
	}
	next, err := client.Subscribe(t.Context())
	require.NoError(t, err)
	require.NoError(t, next.Close())
}

func TestSubscriptionHandshake(t *testing.T) {
	for _, tc := range []struct {
		name, media, first string
		want               error
	}{
		{"HTML fallback", "text/html", connected, opencode.ErrProtocol},
		{"wrong event", "text/event-stream", "data: {\"id\":\"evt_1\",\"type\":\"other\",\"data\":{}}\n\n", opencode.ErrProtocol},
		{"stalled", "text/event-stream", ": ping\n\n", context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attempts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if attempts.Add(1) == 1 {
					w.Header().Set("Content-Type", tc.media)
					fmt.Fprint(w, tc.first)
					w.(http.Flusher).Flush()
					<-r.Context().Done()
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, connected)
			}))
			t.Cleanup(server.Close)
			client := connect(t, opencode.ConnectOptions{URL: server.URL, Timeout: time.Second, MaxConnsPerHost: 1})
			_, err := client.Subscribe(t.Context())
			require.ErrorIs(t, err, tc.want)
			next, err := client.Subscribe(t.Context())
			require.NoError(t, err)
			require.NoError(t, next.Close())
		})
	}
}

func TestListChildren(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/session", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.RawQuery {
		case "parentID=root":
			fmt.Fprint(w, `{"data":[{"id":"first","parentID":"root"}],"cursor":{"next":"second"}}`)
		case "cursor=second":
			fmt.Fprint(w, `{"data":[{"id":"second","parentID":"root"}],"cursor":{}}`)
		case "parentID=foreign":
			fmt.Fprint(w, `{"data":[{"id":"wrong","parentID":"root"}]}`)
		case "parentID=fork":
			fmt.Fprint(w, `{"data":[{"id":"other","fork":{"sessionID":"fork"}}]}`)
		default:
			t.Errorf("unexpected query %s", r.URL.RawQuery)
		}
	}))
	t.Cleanup(server.Close)
	client := connect(t, opencode.ConnectOptions{URL: server.URL})
	children, err := client.ListChildren(t.Context(), "root")
	require.NoError(t, err)
	require.Len(t, children, 2)
	assert.Equal(t, "first", children[0].ID)
	assert.Equal(t, "second", children[1].ID)
	for _, parent := range []string{"foreign", "fork"} {
		_, err := client.ListChildren(t.Context(), parent)
		assert.ErrorIs(t, err, opencode.ErrProtocol)
	}
}
