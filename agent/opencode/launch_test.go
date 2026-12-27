package agentopencode_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/opencode"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestLaunchPeer(t *testing.T) {
	mode := os.Getenv("SDK_OPENCODE_PEER")
	if mode == "" {
		return
	}
	password := os.Getenv("OPENCODE_SERVER_PASSWORD")
	if len(password) < 20 || password != os.Getenv("OPENCODE_PASSWORD") || os.Getenv("SDK_PARENT_ONLY") != "" ||
		!slices.Equal(os.Args[len(os.Args)-4:], []string{"serve", "--stdio", "--port", "0"}) {
		os.Exit(2)
	}
	if err := os.WriteFile("started", nil, 0o600); err != nil {
		os.Exit(3)
	}
	switch mode {
	case "exit":
		os.Exit(4)
	case "invalid":
		fmt.Printf("{\"url\":\"https://example.org/%s\"}\n", password)
	case "remote":
		fmt.Println(`{"url":"http://192.0.2.1:8080"}`)
	case "zero-port":
		fmt.Println(`{"url":"http://127.0.0.1:0"}`)
	case "userinfo":
		fmt.Println(`{"url":"http://private-output@127.0.0.1:8080"}`)
	case "malformed":
		fmt.Println("private-output", password)
	case "silent":
	default:
		if mode == "config" {
			probeLaunchConfig(t)
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			user, pass, ok := r.BasicAuth()
			if !ok || user != "opencode" || pass != password || mode == "reject" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.URL.Path == "/api/info" {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"version":"2.6.4"}`)
				return
			}
			if mode == "models" && r.URL.Path != "/api/event" {
				if r.Method != http.MethodGet {
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/model":
					fmt.Fprint(w, modelListResponse)
				case "/api/model/default":
					fmt.Fprint(w, defaultModelResponse)
				default:
					http.NotFound(w, r)
				}
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"id\":\"connected\",\"type\":\"server.connected\",\"data\":{}}\n\n")
			w.(http.Flusher).Flush()
			if mode == "crash" {
				for {
					if _, err := os.Stat("crash"); err == nil {
						os.Exit(5)
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
			<-r.Context().Done()
		}))
		defer server.Close()
		fmt.Printf("{\"url\":%q}\n", server.URL)
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
	if mode == "stuck" {
		time.Sleep(time.Minute)
	}
	require.NoError(t, os.WriteFile("stopped", nil, 0o600))
}

func launchPeer(t *testing.T, mode string) (*agentopencode.Core, string) {
	t.Helper()
	t.Setenv("SDK_PARENT_ONLY", "hidden")
	dir := t.TempDir()
	bin, err := os.Executable()
	require.NoError(t, err)
	opts := &agentopencode.LaunchOptions{
		Executable: bin, Dir: dir, Args: []string{"-test.run=^TestLaunchPeer$", "--"},
		Env: processenv.Complete([]string{"SDK_OPENCODE_PEER=" + mode, "OPENCODE_PASSWORD=old", "OPENCODE_SERVER_PASSWORD=old", "GORACE=atexit_sleep_ms=0"}),
	}
	core := agentopencode.New(agentopencode.Config{Launch: opts})
	opts.Args[0] = "-test.run=none"
	opts.Dir = ""
	opts.Env = processenv.Complete(nil)
	t.Cleanup(func() { _ = core.Stop(context.Background()) })
	return core, dir
}

func TestLaunch(t *testing.T) {
	core, dir := launchPeer(t, "ok")
	ctx, cancel := context.WithCancel(t.Context())
	_, err := core.Start(ctx)
	cancel()
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(dir, "started"))
	_, err = core.Start(t.Context())
	require.NoError(t, err)
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- core.Stop(t.Context()) }()
	}
	require.NoError(t, <-results)
	require.NoError(t, <-results)
	require.NoError(t, core.Wait(t.Context()))
	require.FileExists(t, filepath.Join(dir, "stopped"))
}

func TestLaunchFailure(t *testing.T) {
	for _, mode := range []string{"invalid", "remote", "zero-port", "userinfo", "malformed", "reject", "exit"} {
		t.Run(mode, func(t *testing.T) {
			core, dir := launchPeer(t, mode)
			_, err := core.Start(t.Context())
			require.Error(t, err)
			require.NotContains(t, err.Error(), "private-output")
			require.NotContains(t, err.Error(), "example.org")
			if mode != "reject" && mode != "exit" {
				var failure *agent.Error
				require.ErrorAs(t, err, &failure)
				require.Equal(t, "invalid_server_readiness", failure.Reason)
			}
			require.FileExists(t, filepath.Join(dir, "started"))
			if mode != "exit" {
				require.FileExists(t, filepath.Join(dir, "stopped"))
			}
		})
	}
}

func TestLaunchCancellation(t *testing.T) {
	core, dir := launchPeer(t, "silent")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := core.Start(ctx); result <- err }()
	require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(dir, "started")); return err == nil }, 5*time.Second, 10*time.Millisecond)
	cancel()
	require.ErrorIs(t, <-result, context.Canceled)
	require.FileExists(t, filepath.Join(dir, "stopped"))
}

func TestLaunchShutdownTimeout(t *testing.T) {
	core, _ := launchPeer(t, "stuck")
	_, err := core.Start(t.Context())
	require.NoError(t, err)
	require.ErrorIs(t, core.Stop(t.Context()), context.DeadlineExceeded)
	require.ErrorIs(t, core.Stop(t.Context()), context.DeadlineExceeded)
}

func TestLaunchUnexpectedExit(t *testing.T) {
	core, dir := launchPeer(t, "crash")
	_, err := core.Start(t.Context())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "crash"), nil, 0o600))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(core.Wait(ctx)))
	require.Error(t, core.Stop(ctx))
}

func TestLaunchInvalidConfig(t *testing.T) {
	for name, cfg := range map[string]agentopencode.Config{
		"conflict":  {Launch: &agentopencode.LaunchOptions{}, Connect: agentopencode.Endpoint("http://127.0.0.1")},
		"transport": {Launch: &agentopencode.LaunchOptions{Args: []string{"--hostname=0.0.0.0"}}},
		"env":       {Launch: &agentopencode.LaunchOptions{Env: processenv.Complete([]string{"invalid"})}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := agentopencode.New(cfg).Start(t.Context())
			require.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
		})
	}
}

func TestDefaultLaunch(t *testing.T) {
	if os.PathSeparator != '/' {
		t.Skip("uses a POSIX executable wrapper")
	}
	bin, err := os.Executable()
	require.NoError(t, err)
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("PATH", dir)
	t.Setenv("SDK_PEER_BINARY", bin)
	t.Setenv("SDK_OPENCODE_PEER", "ok")
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	wrapper := `#!/bin/sh
exec "$SDK_PEER_BINARY" -test.run=^TestLaunchPeer$ -- "$@"
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "opencode"), []byte(wrapper), 0o700))
	core := agentopencode.New(agentopencode.Config{})
	_, err = core.Start(t.Context())
	require.NoError(t, err)
	require.NoError(t, core.Stop(t.Context()))
	require.FileExists(t, filepath.Join(dir, "stopped"))
}
