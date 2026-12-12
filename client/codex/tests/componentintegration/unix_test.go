package componentintegration

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/codex"
)

func unixSocketPath(t *testing.T) string {
	t.Helper()
	t.Setenv("TMPDIR", "/tmp")
	return filepath.Join(t.TempDir(), "app #1.sock")
}

func unixPeer(t *testing.T, handler http.Handler) codex.UnixOptions {
	t.Helper()
	path := unixSocketPath(t)
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", path)
	require.NoError(t, err)
	server := &http.Server{Handler: handler, ReadHeaderTimeout: time.Second}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		assert.NoError(t, server.Close())
		assert.ErrorIs(t, <-done, http.ErrServerClosed)
	})
	options := securityOptions("")
	return codex.UnixOptions{Path: path, Initialize: options.Initialize, Limits: options.Limits}
}

func TestUnixWebSocketLifecycle(t *testing.T) {
	closed := make(chan struct{}, 2)
	options := unixPeer(t, securityHandler(t, func(ctx context.Context, conn *websocket.Conn, request *http.Request) error {
		if request.RequestURI != "/" || request.Header.Get("Authorization") != "" {
			return errors.New("unexpected Unix upgrade target or credentials")
		}
		err := securityEcho(ctx, conn, request)
		if ctx.Err() == nil {
			closed <- struct{}{}
		}
		return err
	}))
	for range 2 {
		ctx, cancel := context.WithCancel(t.Context())
		client, err := codex.NewUnix(ctx, options)
		cancel()
		require.NoError(t, err)
		t.Cleanup(func() { _ = client.Close() })
		_, owned := client.LocalProcess()
		assert.False(t, owned)
		var result struct{ OK bool }
		require.NoError(t, client.Call(t.Context(), "synthetic/echo", nil, &result))
		assert.True(t, result.OK)
		require.NoError(t, client.Close())
		select {
		case <-closed:
		case <-time.After(time.Second):
			t.Fatal("peer did not observe socket closure")
		}
		info, err := os.Stat(options.Path)
		require.NoError(t, err)
		assert.NotZero(t, info.Mode()&os.ModeSocket)
	}
}

func TestUnixMissingSocket(t *testing.T) {
	path := unixSocketPath(t)
	client, err := codex.NewUnix(t.Context(), codex.UnixOptions{Path: path})
	assert.Nil(t, client)
	require.ErrorIs(t, err, codex.ErrRemoteTransport)
	assert.NotContains(t, err.Error(), path)
	assert.NoFileExists(t, path)
}

func TestUnixUpgrade(t *testing.T) {
	for _, mode := range []string{"reject", "redirect", "timeout", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var calls atomic.Int32
			options := unixPeer(t, http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				calls.Add(1)
				switch mode {
				case "reject":
					writer.WriteHeader(http.StatusForbidden)
				case "redirect":
					http.Redirect(writer, request, "/elsewhere", http.StatusFound)
				case "cancel":
					cancel()
					fallthrough
				case "timeout":
					<-request.Context().Done()
				}
			}))
			if mode == "timeout" {
				options.Limits.CallTimeout = 250 * time.Millisecond
			}
			client, err := codex.NewUnix(ctx, options)
			assert.Nil(t, client)
			require.ErrorIs(t, err, codex.ErrRemoteTransport)
			assert.EqualValues(t, 1, calls.Load())
			switch mode {
			case "timeout":
				assert.ErrorIs(t, err, context.DeadlineExceeded)
			case "cancel":
				assert.ErrorIs(t, err, context.Canceled)
			case "redirect":
				assert.ErrorContains(t, err, "302")
			case "reject":
				assert.ErrorContains(t, err, "403")
			}
		})
	}
}

func TestUnixFrameLimit(t *testing.T) {
	options := unixPeer(t, securityHandler(t, func(ctx context.Context, conn *websocket.Conn, _ *http.Request) error {
		request, err := securityRead(ctx, conn)
		if err != nil {
			return err
		}
		return conn.Write(ctx, websocket.MessageText, securityResponse(request.ID, `"`+strings.Repeat("x", 1024)+`"`))
	}))
	options.Limits.MaxFrameBytes = 1024
	client, err := codex.NewUnix(t.Context(), options)
	require.NoError(t, err)
	defer client.Close()
	assert.ErrorIs(t, client.Call(t.Context(), "synthetic/large", nil, nil), codex.ErrFrameTooLarge)
}
