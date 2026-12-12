package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/internal/codexbridge"
)

func TestFailedResumeDiscardsEarlyNotifications(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sdkReader, peerWriter := io.Pipe()
		peerReader, sdkWriter := io.Pipe()
		var client *Client
		owners := make(chan *Session, 3)
		peerDone := make(chan error, 1)
		go func() {
			defer peerWriter.Close()
			defer peerReader.Close()
			scanner := bufio.NewScanner(peerReader)
			for scanner.Scan() {
				var request struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
				}
				if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
					peerDone <- err
					return
				}
				var response string
				switch request.Method {
				case "initialize":
					response = `{"userAgent":"synthetic","codexHome":"/synthetic","platformFamily":"unix","platformOs":"linux"}`
				case "thread/resume":
					client.mu.Lock()
					owners <- client.ownership.ownerLocked("resume-target")
					client.mu.Unlock()
					if _, err := fmt.Fprintln(peerWriter, `{"method":"future/early","params":{"threadId":"resume-target"}}`); err != nil {
						peerDone <- err
						return
					}
					if _, err := fmt.Fprintf(peerWriter, "{\"id\":%s,\"error\":{\"code\":-32603,\"message\":\"failed after notification\"}}\n", request.ID); err != nil {
						peerDone <- err
						return
					}
					continue
				case "thread/unsubscribe":
					response = `{"status":"unsubscribed"}`
				default:
					continue
				}
				if _, err := fmt.Fprintf(peerWriter, "{\"id\":%s,\"result\":%s}\n", request.ID, response); err != nil {
					peerDone <- err
					return
				}
			}
			peerDone <- scanner.Err()
		}()
		var err error
		client, err = newStreams(context.Background(), StdioOptions{}, codexbridge.Transport{
			Reader: sdkReader, Writer: sdkWriter,
		})
		require.NoError(t, err)
		defer client.Close()
		for range 3 {
			s, openErr := Open(context.Background(), SessionOptions{
				Client: client, Resume: &types.ThreadResumeParams{ThreadID: "resume-target"},
			})
			require.Error(t, openErr)
			require.Nil(t, s)
			var call *CallError
			require.ErrorAs(t, openErr, &call)
			assert.Equal(t, Responded, call.Dispatch)
			var released *ResumeReleasedError
			assert.ErrorAs(t, openErr, &released)
			owner := <-owners
			require.NotNil(t, owner)
			// Keep the test leak-free even when the resource assertion fails.
			assert.Zero(t, owner.queue.Stats().Items, "failed Open never returns a consumer")
			require.NoError(t, owner.Abort())
		}
		require.NoError(t, client.Close())
		require.NoError(t, <-peerDone)
	})
}

func TestResumeReleaseProofRequiresKnownOutcomeAndDetach(t *testing.T) {
	for _, test := range []struct {
		name          string
		halfClose     bool
		resumeTimeout bool
		detachTimeout bool
	}{
		{name: "half closed after dispatch", halfClose: true},
		{name: "detach timeout after rejection", detachTimeout: true},
		{name: "resume timeout with confirmed detach", resumeTimeout: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				sdkReader, peerWriter := io.Pipe()
				peerReader, sdkWriter := io.Pipe()
				var client *Client
				var methods []string
				finishPeer := make(chan struct{})
				peerDone := make(chan error, 1)
				go func() {
					defer peerWriter.Close()
					defer peerReader.Close()
					scanner := bufio.NewScanner(peerReader)
					for scanner.Scan() {
						var request struct {
							ID     json.RawMessage `json:"id"`
							Method string          `json:"method"`
						}
						if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
							peerDone <- err
							return
						}
						methods = append(methods, request.Method)
						var reply string
						switch request.Method {
						case "initialize":
							reply = `"result":{"userAgent":"synthetic","codexHome":"/synthetic","platformFamily":"unix","platformOs":"linux"}`
						case "initialized":
							continue
						case "thread/resume":
							if test.resumeTimeout {
								continue
							}
							if test.halfClose {
								if err := client.CloseInput(); err != nil {
									peerDone <- err
									return
								}
							}
							reply = `"error":{"code":-32603,"message":"synthetic rejection"}`
						case "thread/unsubscribe":
							if test.detachTimeout {
								continue
							}
							reply = `"result":{"status":"unsubscribed"}`
						default:
							peerDone <- fmt.Errorf("unexpected method %s", request.Method)
							return
						}
						if _, err := fmt.Fprintf(peerWriter, "{\"id\":%s,%s}\n", request.ID, reply); err != nil {
							peerDone <- err
							return
						}
						if test.halfClose && request.Method == "thread/resume" {
							<-finishPeer
						}
					}
					peerDone <- scanner.Err()
				}()
				limits := DefaultLimits()
				limits.CallTimeout = time.Second
				limits.ShutdownTimeout = time.Second
				var err error
				client, err = newStreams(t.Context(), StdioOptions{Limits: limits}, codexbridge.Transport{
					Reader: sdkReader, Writer: sdkWriter,
				})
				require.NoError(t, err)
				defer func() {
					close(finishPeer)
					assert.NoError(t, client.Close())
					assert.NoError(t, <-peerDone)
					expected := []string{"initialize", "initialized", "thread/resume"}
					if !test.halfClose {
						expected = append(expected, "thread/unsubscribe")
					}
					assert.Equal(t, expected, methods)
				}()
				options := SessionOptions{Client: client, Resume: &types.ThreadResumeParams{ThreadID: "resume-target"}}
				session, err := Open(t.Context(), options)
				require.Error(t, err)
				assert.Nil(t, session)
				var released *ResumeReleasedError
				assert.NotErrorAs(t, err, &released)
				var call *CallError
				require.ErrorAs(t, err, &call)
				assert.Equal(t, "thread/resume", call.Method)
				if test.resumeTimeout {
					assert.Equal(t, OutcomeUnknown, call.Dispatch)
					assert.ErrorIs(t, err, context.DeadlineExceeded)
				} else {
					assert.Equal(t, Responded, call.Dispatch)
					var rpc *RPCError
					require.ErrorAs(t, err, &rpc)
					assert.EqualValues(t, -32603, rpc.Code)
					if test.detachTimeout {
						assert.ErrorIs(t, err, context.DeadlineExceeded)
					}
					_, retryErr := Open(t.Context(), options)
					assert.ErrorIs(t, retryErr, ErrOwnershipConflict)
				}
			})
		})
	}
}
