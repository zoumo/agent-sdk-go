package agentcodex_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/codex"
	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestLaunchListenerPeer(t *testing.T) {
	mode := os.Getenv("SDK_LISTENER_TEST")
	if mode == "" {
		return
	}
	require.NoError(t, os.WriteFile("started", []byte(mode), 0o600))
	if mode == "exit" {
		return
	}
	if mode == "stall" {
		time.Sleep(10 * time.Second)
		return
	}
	index := slices.Index(os.Args, "--listen")
	require.Positive(t, index)
	require.False(t, slices.Contains(os.Args[index+1:], "--listen"))
	require.Contains(t, os.Args, "app-server")
	endpoint, err := url.Parse(os.Args[index+1])
	require.NoError(t, err)
	network, address := "tcp", endpoint.Host
	if endpoint.Scheme == "unix" {
		network, address = "unix", endpoint.Path
	}
	if mode == "symlink" {
		target := filepath.Join(filepath.Dir(filepath.Dir(address)), "daemon.sock")
		require.NoError(t, os.Symlink(target, address))
		address = target
	}
	if mode == "contended" {
		require.NoError(t, os.WriteFile("peer.sock", []byte("another owner"), 0o600))
	}
	time.Sleep(60 * time.Millisecond)
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), network, address)
	require.NoError(t, err)
	if mode == "bound-exit" {
		os.Exit(3)
	}
	server := http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "" || mode == "reject" {
			writer.WriteHeader(http.StatusForbidden)
			return
		}
		conn, openErr := websocket.Accept(writer, request, nil)
		if openErr != nil {
			return
		}
		defer conn.CloseNow()
		ctx := request.Context()
		for {
			_, data, readErr := conn.Read(ctx)
			if readErr != nil {
				return
			}
			var message struct {
				ID     json.RawMessage
				Method string
			}
			if json.Unmarshal(data, &message) != nil {
				return
			}
			var result string
			switch message.Method {
			case "initialize":
				if mode == "invalid" {
					_ = conn.Write(ctx, websocket.MessageText, fmt.Appendf(nil, `{"id":%s,"error":{"code":-32602,"message":"invalid"}}`, message.ID))
					return
				}
				result = `{"userAgent":"peer","codexHome":"/tmp","platformFamily":"unix","platformOs":"linux"}`
			case "initialized":
				continue
			case "config/read":
				result = configuredCodexFeature
			case "thread/start":
				result = codexThreadStartResult("owned")
			case "thread/unsubscribe":
				result = `{"status":"unsubscribed"}`
			case "synthetic/exit":
				os.Exit(3)
			case "synthetic/drop":
				return
			default:
				return
			}
			if conn.Write(ctx, websocket.MessageText, fmt.Appendf(nil, `{"id":%s,"result":%s}`, message.ID, result)) != nil {
				return
			}
		}
	})}
	require.NoError(t, server.Serve(listener))
}

func listenerConfig(t *testing.T, network, mode string) agentcodex.Config {
	t.Helper()
	t.Setenv("TMPDIR", "/tmp")
	dir := t.TempDir()
	address := "unix://" + filepath.Join(dir, "peer.sock")
	if network == "tcp" {
		listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
		require.NoError(t, err)
		address = "ws://" + listener.Addr().String()
		require.NoError(t, listener.Close())
	}
	executable, err := os.Executable()
	require.NoError(t, err)
	return agentcodex.Config{Launch: &agentcodex.LaunchOptions{Listen: address, Dir: dir, Executable: executable, Args: []string{"-test.run=^TestLaunchListenerPeer$"}, Env: processenv.Declaration{}.WithOverrides("SDK_LISTENER_TEST=" + mode)}}
}

func TestLaunchListenerLifecycle(t *testing.T) {
	for _, network := range []string{"unix", "tcp"} {
		t.Run(network, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			config := listenerConfig(t, network, "serve")
			wrapper := filepath.Join(config.Launch.Dir, "wrapper")
			require.NoError(t, os.WriteFile(wrapper, []byte("#!/bin/sh\n\"$@\" &\nwait\n"), 0o700))
			config.Launch.Args = append([]string{config.Launch.Executable}, config.Launch.Args...)
			config.Launch.Executable = wrapper
			core := agentcodex.New(config)
			t.Cleanup(func() { _ = core.Stop(context.Background()) })
			_, err := core.Start(ctx)
			require.NoError(t, err)
			process, ok := core.LocalProcess()
			require.True(t, ok)
			require.FileExists(t, filepath.Join(config.Launch.Dir, "started"))
			other := agentcodex.New(config)
			_, err = other.Start(ctx)
			require.Error(t, err)
			session, err := core.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
			require.NoError(t, err)
			require.NoError(t, session.Close(ctx))
			require.NoError(t, core.Stop(ctx))
			exit, err := process.WaitExit(ctx)
			require.NoError(t, err)
			require.True(t, exit.Expected)
			require.NoError(t, process.WaitRelease(ctx))
			require.NoFileExists(t, filepath.Join(config.Launch.Dir, "peer.sock"))
		})
	}
}

func TestLaunchListenerReleaseFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can unlink the socket in a read-only directory")
	}
	for _, mode := range []string{"stop", "exit"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			config := listenerConfig(t, "unix", "serve")
			core := agentcodex.New(config)
			t.Cleanup(func() { _ = core.Stop(context.Background()) })
			_, err := core.Start(ctx)
			require.NoError(t, err)
			process, ok := core.LocalProcess()
			require.True(t, ok)
			dir := config.Launch.Dir
			require.NoError(t, os.Chmod(dir, 0o500))
			defer func() { require.NoError(t, os.Chmod(dir, 0o700)) }()
			var terminal error
			if mode == "exit" {
				client, err := core.NativeClient()
				require.NoError(t, err)
				require.Error(t, client.Call(ctx, "synthetic/exit", nil, nil))
				terminal = core.Wait(ctx)
				var failure *agent.Error
				require.ErrorAs(t, terminal, &failure)
				require.Equal(t, agent.ErrorUnavailable, failure.Code)
				require.Equal(t, agent.ErrorReasonCoreTerminated, failure.Reason)
			}
			stop := core.Stop(ctx)
			require.ErrorIs(t, stop, os.ErrPermission)
			exit, err := process.WaitExit(ctx)
			require.NoError(t, err)
			if mode == "stop" {
				terminal = stop
				require.True(t, exit.Expected)
			} else {
				require.False(t, exit.Expected)
			}
			release := process.WaitRelease(ctx)
			require.ErrorIs(t, release, os.ErrPermission)
			require.FileExists(t, filepath.Join(dir, "peer.sock"))
			require.Same(t, stop, core.Stop(ctx))
			_, err = core.Start(ctx)
			require.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
			cancel()
			require.Same(t, terminal, core.Wait(ctx))
			require.Same(t, release, process.WaitRelease(ctx))
			repeated, err := process.WaitExit(ctx)
			require.NoError(t, err)
			require.Equal(t, exit, repeated)
		})
	}
}

func TestLaunchListenerReconnectAndExit(t *testing.T) {
	for _, network := range []string{"unix", "tcp"} {
		t.Run(network, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			config := listenerConfig(t, network, "serve")
			core := agentcodex.New(config)
			t.Cleanup(func() { _ = core.Stop(context.Background()) })
			_, err := core.Start(ctx)
			require.NoError(t, err)
			process, ok := core.LocalProcess()
			require.True(t, ok)
			previous, err := core.NativeClient()
			require.NoError(t, err)
			require.Error(t, previous.Call(ctx, "synthetic/drop", nil, nil))
			require.Eventually(t, func() bool { current, getErr := core.NativeClient(); return getErr == nil && current != previous }, 3*time.Second, 10*time.Millisecond)
			current, err := core.NativeClient()
			require.NoError(t, err)
			require.Error(t, current.Call(ctx, "synthetic/exit", nil, nil))
			require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(core.Wait(ctx)))
			exit, err := process.WaitExit(ctx)
			require.NoError(t, err)
			require.False(t, exit.Expected)
			require.NoError(t, process.WaitRelease(ctx))
			require.NoFileExists(t, filepath.Join(config.Launch.Dir, "peer.sock"))
		})
	}
}

func TestLaunchListenerFailure(t *testing.T) {
	for _, mode := range []string{"exit", "bound-exit", "stall", "reject", "invalid"} {
		t.Run(mode, func(t *testing.T) {
			config := listenerConfig(t, "unix", mode)
			core := agentcodex.New(config)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if mode == "stall" {
				time.AfterFunc(300*time.Millisecond, cancel)
			}
			_, err := core.Start(ctx)
			require.Error(t, err)
			require.FileExists(t, filepath.Join(config.Launch.Dir, "started"))
			require.NoFileExists(t, filepath.Join(config.Launch.Dir, "peer.sock"))
			entries, err := os.ReadDir(config.Launch.Dir)
			require.NoError(t, err)
			require.Len(t, entries, 1)
			require.NoError(t, core.Stop(t.Context()))
		})
	}
}

func TestLaunchListenerInvalidFrameLimit(t *testing.T) {
	config := listenerConfig(t, "unix", "serve")
	config.Limits = codex.Limits{MaxFrameBytes: math.MaxInt}
	if int64(config.Limits.MaxFrameBytes) != math.MaxInt64 {
		t.Skip("requires 64-bit int")
	}
	config.Launch.Executable = filepath.Join(config.Launch.Dir, "absent")
	_, err := agentcodex.New(config).Start(t.Context())
	require.ErrorContains(t, errors.Unwrap(err), "remote frame limit is too large")
}

func TestLaunchListenerPreservesReplacement(t *testing.T) {
	config := listenerConfig(t, "unix", "serve")
	path := filepath.Join(config.Launch.Dir, "peer.sock")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	core := agentcodex.New(config)
	t.Cleanup(func() { _ = core.Stop(context.Background()) })
	_, err := core.Start(ctx)
	require.NoError(t, err)
	require.NoError(t, os.Remove(path))
	replacement, err := (&net.ListenConfig{}).Listen(ctx, "unix", path)
	require.NoError(t, err)
	defer replacement.Close()
	require.NoError(t, core.Stop(ctx))
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	require.NoError(t, err)
	require.NoError(t, conn.Close())
}

func TestLaunchListenerUnixPublication(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	config := listenerConfig(t, "unix", "contended")
	path := filepath.Join(config.Launch.Dir, "peer.sock")
	_, err := agentcodex.New(config).Start(ctx)
	require.ErrorIs(t, err, os.ErrExist)
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "another owner", string(content))
	require.NoError(t, os.Remove(path))

	for range 2 {
		config.Launch.Env = processenv.Declaration{}.WithOverrides("SDK_LISTENER_TEST=symlink")
		core := agentcodex.New(config)
		t.Cleanup(func() { _ = core.Stop(context.Background()) })
		_, err := core.Start(ctx)
		require.NoError(t, err)
		target, err := os.Readlink(path)
		require.NoError(t, err)
		require.NoError(t, core.Stop(ctx))
		_, err = os.Lstat(path)
		require.ErrorIs(t, err, os.ErrNotExist)
		require.NoError(t, os.Remove(target))
	}
}

func TestLaunchListenerLongUnixPath(t *testing.T) {
	config := listenerConfig(t, "unix", "serve")
	root := config.Launch.Dir
	dir := filepath.Join(root, strings.Repeat("a", 88-len(root)))
	require.NoError(t, os.Mkdir(dir, 0o700))
	path := filepath.Join(dir, "peer.sock")
	config.Launch.Listen = "unix://" + path
	core := agentcodex.New(config)
	t.Cleanup(func() { _ = core.Stop(context.Background()) })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := core.Start(ctx)
	require.NoError(t, err)
	target, err := os.Readlink(path)
	require.NoError(t, err)
	require.True(t, filepath.IsAbs(target))
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	require.NoError(t, err)
	require.NoError(t, conn.Close())
	require.NoError(t, core.Stop(ctx))
	require.NoDirExists(t, filepath.Dir(target))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries)
}
