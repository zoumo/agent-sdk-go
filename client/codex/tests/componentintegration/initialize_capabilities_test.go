package componentintegration

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/codexstream"
)

func TestInitializeWireDefaultsPreserveCapabilitiesAcrossTransports(t *testing.T) {
	for _, transport := range []string{"stdio", "streams", "ws"} {
		for _, test := range []struct {
			name, capabilities, want string
		}{
			{"omitted capabilities", "", `{"experimentalApi":true}`},
			{"omitted experimentalApi", `,"capabilities":{"explicitGatewayOauth":true,"optOutNotificationMethods":["thread/started"],"extensions":{"feature":{"version":1}},"futureFlag":null}`, `{"experimentalApi":true,"explicitGatewayOauth":true,"optOutNotificationMethods":["thread/started"],"extensions":{"feature":{"version":1}},"futureFlag":null}`},
			{"explicit false", `,"capabilities":{"experimentalApi":false,"requestAttestation":true,"optOutNotificationMethods":null}`, `{"experimentalApi":false,"requestAttestation":true,"optOutNotificationMethods":null}`},
		} {
			t.Run(transport+"/"+test.name, func(t *testing.T) {
				const info = `"clientInfo":{"name":"contract-test","title":"Handshake check","version":"1","futureInfo":null},"futureInitialize":{"value":9007199254740993}`
				var options types.InitializeParams
				require.NoError(t, json.Unmarshal([]byte("{"+info+test.capabilities+"}"), &options))

				var actual json.RawMessage
				if transport == "streams" {
					actual = streamInitializeParams(t, options)
				} else {
					f, err := openFakeWithInitialize(t, "contract", codex.Limits{}, options)
					require.NoError(t, err)
					t.Cleanup(func() { _ = f.c.Close() })
					waitTrace(t, f.trace, "initialized")
					require.NoError(t, f.c.Close())
					frames := trace(t, f.trace)
					require.GreaterOrEqual(t, len(frames), 2)
					require.Equal(t, "initialize", frames[0].Method)
					require.Equal(t, "initialized", frames[1].Method)
					actual = frames[0].Params
				}
				require.JSONEq(t, "{"+info+`,"capabilities":`+test.want+"}", string(actual))

				unchanged, err := json.Marshal(options)
				require.NoError(t, err)
				require.JSONEq(t, "{"+info+test.capabilities+"}", string(unchanged))
			})
		}
	}
}

func streamInitializeParams(t *testing.T, options types.InitializeParams) json.RawMessage {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	peerInput, sdkOutput := io.Pipe()
	sdkInput, peerOutput := io.Pipe()
	t.Cleanup(func() {
		_ = peerInput.Close()
		_ = peerOutput.Close()
	})
	type result struct {
		initialize, initialized map[string]json.RawMessage
		err                     error
	}
	done := make(chan result, 1)
	go func() {
		reader := bufio.NewReader(peerInput)
		init, err := readCodexFrame(reader)
		if err == nil {
			err = writeCodexResponse(peerOutput, init["id"])
		}
		if err != nil {
			done <- result{err: err}
			return
		}
		initialized, err := readCodexFrame(reader)
		done <- result{init, initialized, err}
		_, _ = io.Copy(io.Discard, reader)
		_ = peerOutput.Close()
	}()
	client, err := codexstream.NewClient(ctx, codexstream.Options{Initialize: options}, codexstream.Transport{Reader: sdkInput, Writer: sdkOutput})
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	select {
	case got := <-done:
		require.NoError(t, got.err)
		require.JSONEq(t, `"initialize"`, string(got.initialize["method"]))
		require.JSONEq(t, `"initialized"`, string(got.initialized["method"]))
		return got.initialize["params"]
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		return nil
	}
}
