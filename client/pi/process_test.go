package pi_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/pi"
	"github.com/zoumo/agent-sdk-go/processenv"
)

// A synthetic process peer for exact argv, native identity and orderly EOF.
func TestPiProcessPeer(t *testing.T) {
	if os.Getenv("PI_TEST_PROCESS_PEER") != "1" {
		return
	}
	args := os.Args
	state := map[string]string{"sessionId": "fresh"}
	if i := slices.Index(args, "--session"); i >= 0 && i+1 < len(args) {
		body, err := os.ReadFile(args[i+1])
		if err != nil {
			os.Exit(2)
		}
		var h struct{ ID string }
		if json.Unmarshal(body, &h) != nil {
			os.Exit(2)
		}
		state["sessionId"] = h.ID
		state["sessionFile"] = args[i+1]
	}
	if i := slices.Index(args, "--append-system-prompt"); i >= 0 && i+1 < len(args) {
		text, err := os.ReadFile(args[i+1])
		if err != nil || string(text) != os.Getenv("PI_TEST_PROMPT") {
			os.Exit(3)
		}
	}
	mode := slices.Index(args, "--mode")
	if mode < 0 || mode+1 >= len(args) || args[mode+1] != "rpc" {
		os.Exit(4)
	}
	if want := os.Getenv("PI_TEST_SESSION_DIR"); want != "" {
		index := slices.Index(args, "--session-dir")
		if index < 0 || index+1 >= len(args) || args[index+1] != want {
			os.Exit(14)
		}
	}
	if extensions := os.Getenv("PI_TEST_EXTENSIONS"); extensions != "" {
		want := []string{"-e", "builtin:mcp"}
		if extensions == "explicit-only" {
			want = append([]string{"--no-extensions"}, want...)
		}
		if !slices.Equal(args[mode+2:], want) {
			os.Exit(13)
		}
	}
	if diagnostic := os.Getenv("PI_TEST_STDERR"); diagnostic != "" {
		if _, err := fmt.Fprintln(os.Stderr, diagnostic); err != nil {
			os.Exit(11)
		}
	}
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var c command
		if json.Unmarshal(sc.Bytes(), &c) != nil {
			os.Exit(5)
		}
		reply := map[string]any{"type": "response", "command": c.Type, "success": true, "id": c.ID, "data": state}
		if err := json.NewEncoder(os.Stdout).Encode(reply); err != nil {
			os.Exit(6)
		}
		if os.Getenv("PI_TEST_STDOUT_EOF") == "1" {
			if err := os.Stdout.Close(); err != nil {
				os.Exit(15)
			}
		}
		if exit := os.Getenv("PI_TEST_EXIT_CODE"); exit != "" {
			code, err := strconv.Atoi(exit)
			if err != nil {
				os.Exit(16)
			}
			if os.Getenv("PI_TEST_EXIT_EVENT") == "1" {
				if _, err := fmt.Fprintln(os.Stdout, `{"type":"agent_end","messages":[]}`); err != nil {
					os.Exit(17)
				}
			}
			waitForPeerRelease(os.Getenv("PI_TEST_EXIT_GATE"))
			os.Exit(code)
		}
		if hold := os.Getenv("PI_TEST_STDOUT_HOLD"); hold != "" {
			child := exec.CommandContext(t.Context(), args[0], "-test.run=^TestPiStdoutHolder$", "--", hold)
			child.Stdout = os.Stdout
			if err := child.Start(); err != nil {
				os.Exit(9)
			}
			if _, err := fmt.Fprintln(os.Stdout, `{"type":"agent_end","messages":[]}`); err != nil {
				os.Exit(10)
			}
			os.Exit(7)
		}
	}
	if err := sc.Err(); err != nil {
		os.Exit(7)
	}
	if diagnostic := os.Getenv("PI_TEST_FINAL_STDERR"); diagnostic != "" {
		if _, err := fmt.Fprintln(os.Stderr, diagnostic); err != nil {
			os.Exit(12)
		}
	}
	if marker := os.Getenv("PI_TEST_EOF_MARKER"); marker != "" {
		if err := os.WriteFile(marker, []byte("stdin closed"), 0o600); err != nil {
			os.Exit(8)
		}
	}
	if hold := os.Getenv("PI_TEST_EXIT_HOLD"); hold != "" {
		waitForPeerRelease(hold)
	}
	os.Exit(0)
}

// TestPiStdoutHolder keeps the inherited pipe open until the test releases it.
func TestPiStdoutHolder(t *testing.T) {
	if os.Getenv("PI_TEST_PROCESS_PEER") != "1" {
		return
	}
	waitForPeerRelease(os.Args[len(os.Args)-1])
	os.Exit(0)
}

func waitForPeerRelease(hold string) {
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
		if _, err := os.Stat(hold); os.IsNotExist(err) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type blockedStderr struct {
	entered  chan struct{}
	release  chan struct{}
	returned chan struct{}
	once     sync.Once
}

func (w *blockedStderr) Write(p []byte) (int, error) {
	w.once.Do(func() {
		close(w.entered)
		<-w.release
		close(w.returned)
	})
	return len(p), nil
}

func TestCloseWithBlockedStderr(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	for _, tc := range []struct {
		name  string
		force bool
	}{
		{name: "peer exits on EOF"},
		{name: "peer outlasts shutdown grace", force: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			work := t.TempDir()
			marker := filepath.Join(work, "stdin-eof")
			env := []string{
				"PI_TEST_PROCESS_PEER=1", "PI_TEST_STDERR=synthetic diagnostic",
				"PI_TEST_EOF_MARKER=" + marker, "GORACE=atexit_sleep_ms=0",
			}
			if tc.force {
				hold := filepath.Join(work, "hold-exit")
				require.NoError(t, os.WriteFile(hold, nil, 0o600))
				t.Cleanup(func() { assert.NoError(t, os.Remove(hold)) })
				env = append(env, "PI_TEST_EXIT_HOLD="+hold)
			}
			writer := &blockedStderr{entered: make(chan struct{}), release: make(chan struct{}), returned: make(chan struct{})}
			defer close(writer.release)

			session, err := pi.Open(ctx, pi.Options{
				Command: exe, Args: []string{"-test.run=^TestPiProcessPeer$", "--"},
				Env: processenv.Declaration{}.WithOverrides(env...), Stderr: writer,
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = session.CloseAndDiscard() })
			select {
			case <-writer.entered:
			case <-ctx.Done():
				t.Fatal("peer diagnostic did not reach Stderr")
			}
			t.Cleanup(func() {
				select {
				case <-writer.returned:
				case <-time.After(time.Second):
					t.Error("released Stderr writer did not return")
				}
			})

			closed := make(chan error, 1)
			go func() { closed <- session.Close() }()
			select {
			case err := <-closed:
				if tc.force {
					var exitErr *exec.ExitError
					require.ErrorAs(t, err, &exitErr)
					assert.False(t, exitErr.Success())
				} else {
					require.NoError(t, err)
				}
			case <-time.After(4 * time.Second):
				t.Error("Close still blocked after four seconds")
			}
			assert.FileExists(t, marker)
		})
	}
}

func TestCloseDrainsStderr(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	exe, err := os.Executable()
	require.NoError(t, err)
	var stderr bytes.Buffer
	session, err := pi.Open(ctx, pi.Options{
		Command: exe,
		Args:    []string{"-test.run=^TestPiProcessPeer$", "--"},
		Env:     processenv.Declaration{}.WithOverrides("PI_TEST_PROCESS_PEER=1", "PI_TEST_STDERR=startup diagnostic", "PI_TEST_FINAL_STDERR=final diagnostic", "GORACE=atexit_sleep_ms=0"),
		Stderr:  &stderr,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.CloseAndDiscard() })
	require.NoError(t, session.Close())
	assert.Equal(t, "startup diagnostic\nfinal diagnostic\n", stderr.String())
}

func TestOpenFinishesWhenDescendantHoldsStdout(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	hold := filepath.Join(t.TempDir(), "hold-stdout")
	require.NoError(t, os.WriteFile(hold, nil, 0o600))
	exe, err := os.Executable()
	require.NoError(t, err)
	s, err := pi.Open(ctx, pi.Options{
		Command: exe,
		Args:    []string{"-test.run=^TestPiProcessPeer$", "--"},
		Env:     processenv.Declaration{}.WithOverrides("PI_TEST_PROCESS_PEER=1", "PI_TEST_STDOUT_HOLD="+hold, "GORACE=atexit_sleep_ms=0"),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, os.Remove(hold))
		_ = s.CloseAndDiscard()
	})

	start := time.Now()
	process := nativePiProcess(t, s)
	exit, err := process.WaitExit(ctx)
	require.NoError(t, err)
	assert.False(t, exit.Expected)
	var exitErr *exec.ExitError
	require.ErrorAs(t, exit.WaitErr, &exitErr)
	assert.Equal(t, 7, exitErr.ExitCode())
	wait, stopWaiting := context.WithTimeout(ctx, 15*time.Millisecond)
	defer stopWaiting()
	require.ErrorIs(t, process.WaitRelease(wait), context.DeadlineExceeded)
	select {
	case <-s.Done():
		t.Logf("Session.Done closed after %v", time.Since(start))
	case <-time.After(4 * time.Second):
		t.Fatalf("Session.Done still open after %v with inherited stdout", time.Since(start))
	}
	assert.ErrorIs(t, s.Err(), exitErr)
	require.ErrorIs(t, process.WaitRelease(wait), context.DeadlineExceeded)
	event, err := s.Receive(ctx)
	require.NoError(t, err)
	assert.Equal(t, "agent_end", event.Type)
	assert.JSONEq(t, `{"type":"agent_end","messages":[]}`, string(event.Raw))
	require.NoError(t, process.WaitRelease(ctx))
	_, err = s.Receive(ctx)
	assert.ErrorIs(t, err, exitErr)
}

func TestNativeExtensionOptions(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	for _, tc := range []struct {
		name         string
		noExtensions bool
	}{
		{"discover", false},
		{"explicit-only", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			session, err := pi.Open(ctx, pi.Options{
				Command: exe, Args: []string{"-test.run=^TestPiProcessPeer$", "--"}, Cwd: t.TempDir(),
				Env:          processenv.Declaration{}.WithOverrides("PI_TEST_PROCESS_PEER=1", "PI_TEST_EXTENSIONS="+tc.name),
				NoExtensions: tc.noExtensions, ExtensionPaths: []string{"builtin:mcp"},
			})
			require.NoError(t, err)
			require.NoError(t, session.CloseAndDiscard())
		})
	}
}

func TestExecutableUsesEffectivePathBeforeAndAfterResolvingEnvironment(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	t.Setenv("PATH", filepath.Dir(exe))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	work := t.TempDir()
	home := t.TempDir()
	for _, tc := range []struct {
		name string
		path string
	}{
		{name: "cleared"},
		{name: "absolute directory", path: filepath.Dir(exe)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			declaration := processenv.Declaration{}.WithOverrides(
				"HOME="+home, "USERPROFILE="+home, "PI_TEST_PROCESS_PEER=1",
				"GORACE=atexit_sleep_ms=0", "PATH="+tc.path,
			)
			snapshot, err := declaration.ResolveForDir(work)
			require.NoError(t, err)
			for _, env := range []processenv.Declaration{declaration, snapshot.Declaration()} {
				session, err := pi.Open(ctx, pi.Options{
					Cwd: work, Command: filepath.Base(exe), Args: []string{"-test.run=^TestPiProcessPeer$", "--"},
					Env: env,
				})
				if tc.path == "" {
					if session != nil {
						_ = session.CloseAndDiscard()
					}
					require.ErrorIs(t, err, exec.ErrNotFound)
					continue
				}
				require.NoError(t, err)
				assert.Equal(t, "fresh", session.ID())
				require.NoError(t, session.CloseAndDiscard())
			}
		})
	}
}

func TestOpenAndExactResume(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	work := t.TempDir()
	marker := filepath.Join(work, "peer-exit")
	exe, err := os.Executable()
	require.NoError(t, err)
	base := pi.Options{Cwd: work, SessionDir: work, Command: exe, Args: []string{"-test.run=^TestPiProcessPeer$", "--"}, Env: processenv.Declaration{}.WithOverrides(
		"PI_TEST_PROCESS_PEER=1", "PI_TEST_PROMPT=existing.txt", "PI_TEST_EOF_MARKER="+marker, "GORACE=atexit_sleep_ms=0",
		"PI_TEST_SESSION_DIR="+work, "PI_CODING_AGENT_SESSION_DIR="+t.TempDir(),
	), AdditionalSystemPrompt: "existing.txt"}
	require.NoError(t, os.WriteFile(filepath.Join(work, "existing.txt"), []byte("different file contents"), 0o600))
	openCtx, cancelOpen := context.WithCancel(ctx)
	defer cancelOpen()
	opened, err := pi.Open(openCtx, base)
	require.NoError(t, err)
	t.Cleanup(func() { _ = opened.CloseAndDiscard() })
	cancelOpen()
	state, err := opened.State(ctx)
	require.NoError(t, err)
	assert.Equal(t, "fresh", opened.ID())
	assert.Equal(t, opened.ID(), state.SessionID)
	require.NoError(t, opened.Close())
	assert.FileExists(t, marker)
	path := filepath.Join(work, "prior.jsonl")
	require.NoError(t, os.WriteFile(path, []byte(fmt.Sprintf(`{"type":"session","version":3,"id":"known-id","cwd":%q}`, work)+"\n"), 0o600))
	foreign := filepath.Join(work, "foreign.jsonl")
	writeSavedFile(t, foreign, savedHeader(t, "known-id", t.TempDir(), 3, nil)+"\n")
	oversized := filepath.Join(work, "oversized.jsonl")
	writeSavedFile(t, oversized, savedHeader(t, "oversized-id", work, 3, map[string]any{"extra": strings.Repeat("x", 1<<20)})+"\n")
	o := base
	o.ResumeID = "known-id"
	scope := pi.HistoryScope{Cwd: work, SessionDir: work}
	info, err := pi.GetSessionInfo(ctx, scope, o.ResumeID)
	require.NoError(t, err)
	require.Equal(t, path, info.SessionFile)
	s, err := pi.Open(ctx, o)
	require.NoError(t, err)
	require.Equal(t, "known-id", s.ID())
	state, err = s.State(ctx)
	require.NoError(t, err)
	assert.Equal(t, info.SessionFile, state.SessionFile)
	require.NoError(t, s.Close())
	o.SessionFile = path
	s, err = pi.Open(ctx, o)
	require.NoError(t, err)
	require.NoError(t, s.Close())
	o.Command = "/not/executed"
	o.SessionFile = oversized
	o.ResumeID = "oversized-id"
	_, err = pi.Open(ctx, o)
	require.ErrorIs(t, err, bufio.ErrTooLong)
	o.SessionFile = path
	o.ResumeID = "known"
	_, err = pi.Open(ctx, o)
	require.ErrorContains(t, err, "differs")
	o.SessionFile = ""
	_, err = pi.Open(ctx, o)
	require.ErrorIs(t, err, os.ErrNotExist)
	o.ResumeID = "known-id"
	o.SessionFile = foreign
	_, err = pi.Open(ctx, o)
	require.ErrorContains(t, err, "differs from requested cwd")
	o.SessionFile = ""
	o.Cwd = t.TempDir()
	_, err = pi.Open(ctx, o)
	require.ErrorIs(t, err, os.ErrNotExist)
	o.Cwd = work
	require.NoError(t, os.WriteFile(filepath.Join(work, "duplicate.jsonl"), []byte(fmt.Sprintf(`{"type":"session","id":%q,"cwd":%q}`, o.ResumeID, work)+"\n"), 0o600))
	_, err = pi.GetSessionInfo(ctx, scope, o.ResumeID)
	require.ErrorIs(t, err, pi.ErrAmbiguousSession)
	_, err = pi.Open(ctx, o)
	require.ErrorContains(t, err, "ambiguous")
}
