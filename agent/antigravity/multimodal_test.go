package antigravity_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	adapter "github.com/zoumo/agent-sdk-go/agent/antigravity"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
)

func TestMultimodalPromptNegotiation(t *testing.T) {
	for _, method := range []string{"session/new", "session/resume"} {
		t.Run(method, func(t *testing.T) {
			for _, capability := range []struct {
				name   string
				prompt map[string]bool
			}{
				{"audio true", map[string]bool{"audio": true, "embeddedContext": true}},
				{"audio false", map[string]bool{"audio": false, "embeddedContext": true}},
				{"audio missing", map[string]bool{"embeddedContext": true}},
				{"prompt capabilities missing", nil},
			} {
				t.Run(capability.name, func(t *testing.T) {
					core, launches, ctx := newNegotiatingProvider(t, false, adapter.Config{}, capability.prompt)
					coreCaps, err := core.Start(ctx)
					require.NoError(t, err)
					assert.True(t, coreCaps.Supports(agent.CapabilityPromptAudio))

					opts := agent.OpenOptions{Cwd: t.TempDir()}
					var session agent.Session
					if method == "session/resume" {
						session, err = core.Resume(ctx, agent.ResumeOptions{OpenOptions: opts, SessionID: sessionID})
					} else {
						session, err = core.Open(ctx, opts)
					}
					require.NoError(t, err)
					t.Cleanup(func() { require.NoError(t, session.Close(context.Background())) })
					peer := nextLaunch(t, ctx, launches).peer
					peer.next(t, ctx, "initialize")
					peer.next(t, ctx, method)
					stream, err := session.Events()
					require.NoError(t, err)

					audio := capability.prompt["audio"]
					assert.Equal(t, audio, session.Capabilities().Supports(agent.CapabilityPromptAudio))
					audioBlock := agent.ContentBlock{Audio: &agent.ContentBlockAudio{
						MIMEType: "audio/wav", Data: base64.StdEncoding.EncodeToString([]byte("RIFF\x00")),
					}}
					if !audio {
						receipt, err := session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{audioBlock}})
						requireUnsentMedia(t, receipt, err, agent.ErrorUnsupported)
						var classified *agent.Error
						require.ErrorAs(t, err, &classified)
						assert.Equal(t, agent.ErrorReasonContentBlockUnsupported, classified.Reason)
						require.Empty(t, peer.in)
					}

					for _, malformed := range []agent.ContentBlock{
						{Audio: &agent.ContentBlockAudio{MIMEType: "audio/wav", Data: "%"}},
						mediaResource("fixture://invalid.pdf", "application/pdf", "%"),
					} {
						receipt, err := session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{malformed}})
						requireUnsentMedia(t, receipt, err, agent.ErrorInvalidArgument)
						require.Empty(t, peer.in)
					}

					input := textInput("inspect attachments")
					wireContent := `[{"type":"text","text":"inspect attachments"}`
					if audio {
						input.Content = append(input.Content, audioBlock)
						wireContent += `,{"type":"audio","data":"UklGRgA=","mimeType":"audio/wav"}`
					}
					input.Content = append(input.Content,
						mediaResource("fixture://note.pdf", "application/pdf", base64.StdEncoding.EncodeToString([]byte("%PDF-1.4\n"))),
						mediaResource("fixture://movie.mp4", "video/mp4", base64.StdEncoding.EncodeToString([]byte("\x00\x00\x00\x18ftyp"))),
						agent.ContentBlock{ResourceLink: &agent.ContentBlockResourceLink{URI: "fixture://linked.pdf", Name: "link", MIMEType: new("application/pdf")}},
					)
					wireContent += `,{"type":"resource","resource":{"uri":"fixture://note.pdf","blob":"JVBERi0xLjQK","mimeType":"application/pdf"}},`
					wireContent += `{"type":"resource","resource":{"uri":"fixture://movie.mp4","blob":"AAAAGGZ0eXA=","mimeType":"video/mp4"}},`
					wireContent += `{"type":"resource_link","uri":"fixture://linked.pdf","name":"link","mimeType":"application/pdf"}]`

					receipt, err := session.StartOrSteer(ctx, input)
					require.NoError(t, err)
					assert.Equal(t, agent.InputAppliedBestEffort, receipt.Result)
					assert.Equal(t, new(true), receipt.Acceptance.Sent)
					assert.Nil(t, receipt.Acceptance.NativeAccepted)
					request := peer.next(t, ctx, "session/prompt")
					assert.JSONEq(t, `{"sessionId":"synthetic-session","prompt":`+wireContent+`}`, string(request.Params))
					peer.send(t, map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": map[string]any{
						"code": -32602, "message": "model does not support this attachment",
					}})
					failed := nextEvent(t, ctx, stream, agent.EventSessionStateUpdate).Payload.(agent.StateUpdatePayload)
					assert.Equal(t, new(agent.StateIdle), failed.State)
					require.NotNil(t, failed.Error)
					assert.Equal(t, json.Number("-32602"), failed.Error.Code)
					assert.Equal(t, "model does not support this attachment", failed.Error.Message)

					receipt, err = session.StartOrSteer(ctx, textInput("continue without attachments"))
					require.NoError(t, err)
					assert.Equal(t, new(true), receipt.Acceptance.Sent)
					peer.reply(t, peer.next(t, ctx, "session/prompt"), map[string]string{"stopReason": "end_turn"})
					completed := nextEvent(t, ctx, stream, agent.EventSessionStateUpdate).Payload.(agent.StateUpdatePayload)
					assert.Equal(t, "end_turn", completed.StopReason)
					assert.Nil(t, completed.Error)
				})
			}
		})
	}
}

func TestOversizedMultimodalPromptKeepsNativeFrameLimit(t *testing.T) {
	for _, block := range []agent.ContentBlock{
		{Audio: &agent.ContentBlockAudio{MIMEType: "audio/wav", Data: strings.Repeat("YWFh", 256)}},
		mediaResource("fixture://large.pdf", "application/pdf", strings.Repeat("YWFh", 256)),
		mediaResource("fixture://large.mp4", "video/mp4", strings.Repeat("YWFh", 256)),
	} {
		var mimeType string
		if block.Audio != nil {
			mimeType = block.Audio.MIMEType
		} else {
			mimeType = *block.EmbeddedResource.Resource.MIMEType
		}
		t.Run(mimeType, func(t *testing.T) {
			config := adapter.Config{Limits: native.Limits{MaxFrameBytes: 512}}
			core, launches, ctx := newNegotiatingProvider(t, false, config, map[string]bool{"audio": true})
			_, err := core.Start(ctx)
			require.NoError(t, err)
			session, err := core.Open(ctx, agent.OpenOptions{Cwd: t.TempDir()})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, session.Close(context.Background())) })
			peer := nextLaunch(t, ctx, launches).peer
			peer.next(t, ctx, "initialize")
			peer.next(t, ctx, "session/new")

			receipt, err := session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{block}})
			requireUnsentMedia(t, receipt, err, agent.ErrorResourceExhausted)
			require.ErrorIs(t, err, native.ErrFrameTooLarge)
			select {
			case <-session.Done():
			case <-ctx.Done():
				t.Fatal("oversized media did not close the native transport")
			}
			require.Empty(t, peer.in)
			assert.ErrorIs(t, session.Err(), native.ErrFrameTooLarge)
		})
	}
}

func mediaResource(uri, mimeType, blob string) agent.ContentBlock {
	return agent.ContentBlock{EmbeddedResource: &agent.ContentBlockEmbeddedResource{Resource: agent.EmbeddedResource{
		URI: uri, MIMEType: &mimeType, Blob: &blob,
	}}}
}

func requireUnsentMedia(t *testing.T, receipt agent.InputReceipt, err error, code agent.ErrorCode) {
	t.Helper()
	require.Error(t, err)
	assert.Equal(t, code, agent.CodeOf(err))
	assert.Equal(t, agent.InputNotApplied, receipt.Result)
	assert.Equal(t, new(false), receipt.Acceptance.Sent)
	assert.Empty(t, receipt.Submission)
}
