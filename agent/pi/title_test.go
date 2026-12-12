package agentpi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/pi"
	"github.com/zoumo/agent-sdk-go/processenv"
)

const (
	titleSessionID      = "pi-title-session"
	titleInput          = " \u3000会话  标题\t "
	titleTrimmed        = "会话  标题"
	titleMultilineInput = " \n新\r\n标题\t "
	titleMultilineClean = "新 标题"
)

func TestPiTitleReadback(t *testing.T) {
	for _, mode := range []string{"fresh", "persisted", "inject"} {
		t.Run(mode, func(t *testing.T) {
			ctx, core, options, saved, launches := startTitlePeer(t, mode, mode == "inject")
			var opened agent.Session
			var err error
			resume := agent.ResumeOptions{OpenOptions: options, SessionID: titleSessionID}
			if mode == "persisted" {
				history := fmt.Sprintf("{\"type\":\"session\",\"id\":%q,\"cwd\":%q}\n", titleSessionID, options.Cwd) +
					`{"type":"message","id":"msg","parentId":null,"message":{"role":"user","content":"hi"}}` + "\n"
				require.NoError(t, os.WriteFile(saved, []byte(history), 0o600))
				opened, err = core.Resume(ctx, resume)
			} else {
				opened, err = core.Open(ctx, options)
			}
			require.NoError(t, err)
			t.Cleanup(func() { _ = opened.Close(context.Background()) })
			if mode == "inject" {
				_, ok := opened.(agent.Injector)
				require.True(t, ok)
			}
			stream, err := opened.Events()
			require.NoError(t, err)
			setter := titleSetter(t, opened)
			require.NoError(t, setter.SetTitle(ctx, titleInput))
			assertTitleState(t, ctx, opened, titleTrimmed)
			assertLaunchCount(t, launches, 1)
			if mode == "fresh" {
				require.NoError(t, setter.SetTitle(ctx, titleMultilineInput))
				assertTitleState(t, ctx, opened, titleMultilineClean)
				assertLaunchCount(t, launches, 1)
			}
			require.NoError(t, opened.Close(ctx))
			_, err = stream.Next(ctx)
			assert.ErrorIs(t, err, io.EOF, "title acknowledgement must not produce an event")

			if mode != "persisted" {
				assert.NoFileExists(t, saved)
				return
			}
			options.ProcessEnv = map[string]string{"SDK_PI_TITLE_PEER": "readback"}
			resume.OpenOptions = options
			reopened, err := core.Resume(ctx, resume)
			require.NoError(t, err)
			t.Cleanup(func() { _ = reopened.Close(context.Background()) })
			titleSetter(t, reopened)
			assertTitleState(t, ctx, reopened, titleTrimmed)
			require.NoError(t, reopened.Close(ctx))

			replayed, err := core.ResumeWithReplay(ctx, resume)
			require.NoError(t, err)
			t.Cleanup(func() { _ = replayed.Close(context.Background()) })
			titleSetter(t, replayed)
			assertTitleState(t, ctx, replayed, titleTrimmed)
			replayStream, err := replayed.Events()
			require.NoError(t, err)
			ev, err := replayStream.Next(ctx)
			require.NoError(t, err)
			assert.Equal(t, agent.EventUserMessage, ev.Type())
			ev, err = replayStream.Next(ctx)
			require.NoError(t, err)
			completed, ok := ev.Payload.(agent.ReplayCompletedPayload)
			require.True(t, ok)
			controls, ok := completed.Meta["controlRecords"].([]json.RawMessage)
			require.True(t, ok)
			require.Len(t, controls, 1)
			assert.Contains(t, string(controls[0]), `"type":"session_info"`)
			require.NoError(t, replayed.Close(ctx))
		})
	}
}

func TestPiTitleRejectsInvalidCanceledAndClosedWithoutDispatch(t *testing.T) {
	ctx, attached := openTitlePeer(t, "no-write")
	setter := titleSetter(t, attached)
	for _, input := range []string{"", " \t\u3000", "\xff", "标题\x00"} {
		assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(setter.SetTitle(ctx, input)))
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	assert.ErrorIs(t, setter.SetTitle(canceled, titleInput), context.Canceled)
	require.NoError(t, attached.Close(ctx))
	assert.Equal(t, agent.ErrorClosed, agent.CodeOf(setter.SetTitle(ctx, titleInput)))
}

func TestPiTitleClassifiesNativeFailure(t *testing.T) {
	for _, test := range []struct {
		message    string
		code       agent.ErrorCode
		dispatched bool
	}{
		{"Unknown command: set_session_name", agent.ErrorUnsupported, false},
		{"Session name cannot be empty", agent.ErrorNativeRejected, false},
		{"Unknown command: some_other_command", agent.ErrorNativeRejected, false},
		{"mismatched-response", agent.ErrorOutcomeUnknown, true},
	} {
		t.Run(test.message, func(t *testing.T) {
			ctx, attached := openTitlePeer(t, test.message)
			err := titleSetter(t, attached).SetTitle(ctx, titleInput)
			assert.Equal(t, test.code, agent.CodeOf(err))
			if test.dispatched {
				var unknown *pi.DispatchError
				require.ErrorAs(t, err, &unknown)
				assert.True(t, unknown.Sent)
			} else {
				var native *pi.CommandError
				require.ErrorAs(t, err, &native)
				assert.Equal(t, "set_session_name", native.Command)
				assert.Equal(t, test.message, native.Message)
			}
			require.NoError(t, attached.Close(ctx))
		})
	}
}

func TestPiTitleSettlesInFlightWithoutResend(t *testing.T) {
	for _, mode := range []string{"cancel", "close", "close-with-ack"} {
		t.Run(mode, func(t *testing.T) {
			ctx, attached := openTitlePeer(t, mode)
			setter := titleSetter(t, attached)
			stream, err := attached.Events()
			require.NoError(t, err)
			requestCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			result := make(chan error, 1)
			go func() { result <- setter.SetTitle(requestCtx, titleInput) }()
			event, err := stream.Next(ctx)
			require.NoError(t, err)
			received, ok := event.Payload.(agent.UnsupportedNativeEventPayload)
			require.True(t, ok)
			assert.JSONEq(t, `{"type":"fixture_title_received"}`, string(received.Raw))
			cause := io.ErrClosedPipe
			if mode == "cancel" {
				assertTitleState(t, ctx, attached, titleTrimmed)
				cancel()
				cause = context.Canceled
			} else {
				require.NoError(t, attached.Close(ctx))
			}
			select {
			case err := <-result:
				if mode == "close-with-ack" {
					require.NoError(t, err)
					break
				}
				require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(err))
				assert.ErrorIs(t, err, cause)
				var dispatched *pi.DispatchError
				require.ErrorAs(t, err, &dispatched)
				assert.True(t, dispatched.Sent)
			case <-ctx.Done():
				t.Fatal("title request did not settle")
			}
			require.NoError(t, attached.Close(ctx))
			assert.Equal(t, agent.ErrorClosed, agent.CodeOf(setter.SetTitle(ctx, titleInput)))
			_, err = stream.Next(ctx)
			assert.ErrorIs(t, err, io.EOF)
		})
	}
}

func titleSetter(t *testing.T, attached agent.Session) agent.TitleSetter {
	t.Helper()
	setter, ok := attached.(agent.TitleSetter)
	require.True(t, ok)
	return setter
}

func assertTitleState(t *testing.T, ctx context.Context, attached agent.Session, wantName string) {
	t.Helper()
	var concrete *session
	switch s := attached.(type) {
	case *session:
		concrete = s
	case *injectSession:
		concrete = s.session
	case *replaySession:
		concrete = s.session
	case *replayInjectSession:
		concrete = s.session
	default:
		t.Fatalf("unexpected Pi session type %T", attached)
	}
	state, err := concrete.native.State(ctx)
	require.NoError(t, err)
	assert.Equal(t, titleSessionID, attached.ID())
	assert.Equal(t, attached.ID(), state.SessionID)
	want, err := json.Marshal(map[string]string{"sessionId": titleSessionID, "sessionName": wantName})
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(state.Raw))
}

func assertLaunchCount(t *testing.T, path string, want int) {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	assert.Len(t, lines, want)
}

func openTitlePeer(t *testing.T, mode string) (context.Context, agent.Session) {
	t.Helper()
	ctx, core, options, _, _ := startTitlePeer(t, mode, false)
	attached, err := core.Open(ctx, options)
	require.NoError(t, err)
	t.Cleanup(func() { _ = attached.Close(context.Background()) })
	return ctx, attached
}

func startTitlePeer(t *testing.T, mode string, enableInject bool) (context.Context, *Core, agent.OpenOptions, string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	executable, err := os.Executable()
	require.NoError(t, err)
	dir := t.TempDir()
	saved := filepath.Join(dir, "synthetic.jsonl")
	launches := filepath.Join(t.TempDir(), "launches")
	core := New(Config{
		Launch:                 &LaunchOptions{Executable: executable, Args: []string{"-test.run=^TestPiTitlePeer$", "--"}, Env: processenv.Declaration{}.WithOverrides("SDK_PI_TITLE_PEER="+mode, "SDK_PI_TITLE_FILE="+saved, "SDK_PI_TITLE_LAUNCHES="+launches, "PI_CODING_AGENT_SESSION_DIR="+dir)},
		EnableInject:           enableInject,
		DisableContextSampling: true,
	})
	_, err = core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
	return ctx, core, agent.OpenOptions{Cwd: t.TempDir()}, saved, launches
}

func TestPiTitlePeer(t *testing.T) {
	mode := os.Getenv("SDK_PI_TITLE_PEER")
	if mode == "" {
		return
	}
	if err := serveTitlePeer(mode, os.Getenv("SDK_PI_TITLE_FILE"), os.Getenv("SDK_PI_TITLE_LAUNCHES")); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func sanitizePiSessionName(name string) string {
	cleaned := strings.TrimSpace(name)
	for strings.Contains(cleaned, "\r\n") {
		cleaned = strings.ReplaceAll(cleaned, "\r\n", "\n")
	}
	cleaned = strings.NewReplacer("\r", "\n").Replace(cleaned)
	for strings.Contains(cleaned, "\n\n") {
		cleaned = strings.ReplaceAll(cleaned, "\n\n", "\n")
	}
	return strings.TrimSpace(strings.ReplaceAll(cleaned, "\n", " "))
}

func serveTitlePeer(mode, saved, launches string) error {
	if launches != "" {
		f, err := os.OpenFile(launches, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_, writeErr := f.WriteString("launch\n")
		if err := errors.Join(writeErr, f.Close()); err != nil {
			return err
		}
	}
	sessionID, name := titleSessionID, ""
	var history []byte
	var entryList []json.RawMessage
	var leafID string
	if mode == "persisted" || mode == "readback" {
		index := slices.Index(os.Args, "--session")
		if index < 0 || index+1 == len(os.Args) || os.Args[index+1] != saved {
			return errors.New("Pi did not resume the requested synthetic session")
		}
		var err error
		history, err = os.ReadFile(saved)
		if err != nil {
			return err
		}
		entries := json.NewDecoder(strings.NewReader(string(history)))
		for entries.More() {
			var raw json.RawMessage
			if err := entries.Decode(&raw); err != nil {
				return err
			}
			var entry struct{ ID, Name, Type string }
			if err := json.Unmarshal(raw, &entry); err != nil {
				return err
			}
			switch entry.Type {
			case "session":
				sessionID = entry.ID
			case "session_info":
				name = entry.Name
				entryList = append(entryList, raw)
				leafID = entry.ID
			default:
				entryList = append(entryList, raw)
				leafID = entry.ID
			}
		}
	}
	scanner, emit := bufio.NewScanner(os.Stdin), json.NewEncoder(os.Stdout)
	expectedInputs := []string{titleInput}
	switch mode {
	case "readback", "no-write":
		expectedInputs = nil
	case "fresh":
		expectedInputs = []string{titleInput, titleMultilineInput}
	}
	renameCount := 0
	var closingAck map[string]any
	for scanner.Scan() {
		var request map[string]string
		if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
			return err
		}
		command, id := request["type"], request["id"]
		if id == "" {
			return errors.New("Pi RPC request has no command ID")
		}
		reply := map[string]any{"type": "response", "command": command, "id": id, "success": true}
		switch command {
		case "get_state":
			if len(request) != 2 {
				return fmt.Errorf("unexpected get_state fields: %v", request)
			}
			reply["data"] = map[string]string{"sessionId": sessionID, "sessionName": name}
		case "get_commands":
			index := slices.Index(os.Args, "-e")
			if index < 0 || index+1 >= len(os.Args) {
				return errors.New("missing Pi session extension")
			}
			ext := os.Args[index+1]
			reply["data"] = map[string]any{"commands": []map[string]any{
				{"name": "agent-sdk-session-ready", "source": "extension", "sourceInfo": map[string]string{"path": ext}},
				{"name": "agent-sdk-inject", "source": "extension", "sourceInfo": map[string]string{"path": ext}},
			}}
		case "get_entries":
			reply["data"] = map[string]any{"leafId": leafID, "entries": entryList}
		case "set_session_name":
			if renameCount >= len(expectedInputs) || len(request) != 3 || request["name"] != expectedInputs[renameCount] {
				return fmt.Errorf("unexpected title dispatch: %v", request)
			}
			renameCount++
			switch mode {
			case "fresh", "persisted", "inject":
				name = sanitizePiSessionName(request["name"])
				if mode == "persisted" {
					entryID := fmt.Sprintf("info-%d", renameCount)
					line := fmt.Sprintf("{\"type\":\"session_info\",\"id\":%q,\"parentId\":%q,\"name\":%q}\n", entryID, leafID, name)
					leafID = entryID
					history = append(history, line...)
					entryList = append(entryList, json.RawMessage(strings.TrimSpace(line)))
					if err := os.WriteFile(saved, history, 0o600); err != nil {
						return err
					}
				}
			case "mismatched-response":
				reply["command"] = "get_state"
			case "cancel", "close", "close-with-ack":
				name = sanitizePiSessionName(request["name"])
				if mode == "close-with-ack" {
					closingAck = reply
				}
				if err := emit.Encode(map[string]string{"type": "fixture_title_received"}); err != nil {
					return err
				}
				continue
			default:
				reply["success"], reply["error"] = false, mode
			}
		default:
			return fmt.Errorf("unexpected Pi command: %v", request)
		}
		if err := emit.Encode(reply); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if renameCount != len(expectedInputs) {
		return fmt.Errorf("Pi peer received %d title requests, want %d", renameCount, len(expectedInputs))
	}
	if closingAck != nil {
		return emit.Encode(closingAck)
	}
	return nil
}
