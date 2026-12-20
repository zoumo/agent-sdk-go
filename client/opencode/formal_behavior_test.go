package opencode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func newLifecycleServer(handler http.HandlerFunc) (*httptest.Server, *Client) {
	server := httptest.NewServer(handler)
	client, err := New(ConnectOptions{URL: server.URL, Timeout: time.Second})
	if err != nil {
		server.Close()
		panic(err)
	}
	return server, client
}

func writeJSON(response http.ResponseWriter, body string) {
	response.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprint(response, body)
}

func TestFormalOpenCodeLifecycleBehaviorStart(testingT *testing.T) {
	server, client := newLifecycleServer(func(response http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/api/info":
			writeJSON(response, `{"version":"2.0.0"}`)
		case "/api/session":
			writeJSON(response, `{"data":{"id":"ses_a","location":{"directory":"/tmp"}}}`)
		default:
			http.NotFound(response, request)
		}
	})
	defer server.Close()
	defer client.Close()

	if _, err := client.Info(context.Background()); err != nil {
		testingT.Fatal(err)
	}
	session, err := client.CreateSession(context.Background(), &SessionCreateRequest{ID: stringPtr("ses_a")})
	if err != nil {
		testingT.Fatal(err)
	}
	if session.ID != "ses_a" || session.Location.Directory != "/tmp" {
		testingT.Fatalf("unexpected session %#v", session)
	}
}

func TestFormalOpenCodeLifecycleBehaviorCancel(testingT *testing.T) {
	started := make(chan struct{})
	server, client := newLifecycleServer(func(response http.ResponseWriter, request *http.Request) {
		close(started)
		<-request.Context().Done()
	})
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := client.Info(ctx)
		result <- err
	}()
	<-started
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		testingT.Fatalf("expected cancellation, got %v", err)
	}
	_ = client.Close()
}

func TestFormalOpenCodeLifecycleBehaviorDisconnect(testingT *testing.T) {
	server, client := newLifecycleServer(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/api/event" {
			http.NotFound(response, request)
			return
		}
		response.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(response, "data: {\"id\":\"evt_1\",\"type\":\"server.connected\",\"data\":{}}\n\n")
	})
	defer server.Close()
	defer client.Close()

	stream, err := client.Subscribe(context.Background())
	if err != nil {
		testingT.Fatal(err)
	}
	if _, err := stream.Recv(); !errors.Is(err, io.EOF) {
		testingT.Fatalf("expected disconnect EOF, got %v", err)
	}
}

func TestFormalOpenCodeLifecycleBehaviorRecovery(testingT *testing.T) {
	var connections atomic.Int32
	server, client := newLifecycleServer(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/api/event" {
			http.NotFound(response, request)
			return
		}
		connections.Add(1)
		response.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(response, "data: {\"id\":\"evt_1\",\"type\":\"server.connected\",\"data\":{}}\n\n")
	})
	defer server.Close()
	defer client.Close()

	for range 2 {
		stream, err := client.Subscribe(context.Background())
		if err != nil {
			testingT.Fatal(err)
		}
		_ = stream.Close()
	}
	if got := connections.Load(); got != 2 {
		testingT.Fatalf("expected two independent subscriptions, got %d", got)
	}
}

func TestFormalOpenCodeLifecycleBehaviorLateResponse(testingT *testing.T) {
	server, client := newLifecycleServer(func(response http.ResponseWriter, request *http.Request) {
		writeJSON(response, `{"data":{"id":"msg_1","sessionID":"ses_other","type":"user","delivery":"queue","payload":{"text":"late"}}}`)
	})
	defer server.Close()
	defer client.Close()

	_, err := client.Prompt(context.Background(), "ses_current", &SessionPromptRequest{Text: "prompt"})
	if !errors.Is(err, ErrProtocol) {
		testingT.Fatalf("expected stale response rejection, got %v", err)
	}
}

func TestFormalOpenCodeLifecycleBehaviorClose(testingT *testing.T) {
	started := make(chan struct{})
	server, client := newLifecycleServer(func(response http.ResponseWriter, request *http.Request) {
		close(started)
		<-request.Context().Done()
	})
	defer server.Close()

	result := make(chan error, 1)
	go func() {
		_, err := client.Info(context.Background())
		result <- err
	}()
	<-started
	_ = client.Close()
	if err := <-result; !errors.Is(err, ErrClosed) {
		testingT.Fatalf("expected close error, got %v", err)
	}
}

func stringPtr(value string) *string {
	return &value
}
