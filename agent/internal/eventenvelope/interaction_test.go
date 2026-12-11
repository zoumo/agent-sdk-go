package eventenvelope

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestCopyInteractionRequestedContent(t *testing.T) {
	tests := []struct {
		name   string
		block  func(*agent.Annotations) agent.ContentBlock
		mutate func(agent.ContentBlock) *agent.Annotations
	}{
		{
			name: "text",
			block: func(a *agent.Annotations) agent.ContentBlock {
				return agent.ContentBlock{Text: &agent.ContentBlockText{Text: "original", Annotations: a}}
			},
			mutate: func(b agent.ContentBlock) *agent.Annotations {
				b.Text.Text = "changed"
				return b.Text.Annotations
			},
		},
		{
			name: "image",
			block: func(a *agent.Annotations) agent.ContentBlock {
				return agent.ContentBlock{Image: &agent.ContentBlockImage{
					Data: "aW1hZ2U=", MIMEType: "image/png", URI: new("file:///image.png"), Annotations: a,
				}}
			},
			mutate: func(b agent.ContentBlock) *agent.Annotations {
				b.Image.Data = "changed"
				*b.Image.URI = "file:///changed.png"
				return b.Image.Annotations
			},
		},
		{
			name: "audio",
			block: func(a *agent.Annotations) agent.ContentBlock {
				return agent.ContentBlock{Audio: &agent.ContentBlockAudio{
					Data: "YXVkaW8=", MIMEType: "audio/wav", Annotations: a,
				}}
			},
			mutate: func(b agent.ContentBlock) *agent.Annotations {
				b.Audio.Data = "changed"
				return b.Audio.Annotations
			},
		},
		{
			name: "embedded resource",
			block: func(a *agent.Annotations) agent.ContentBlock {
				return agent.ContentBlock{EmbeddedResource: &agent.ContentBlockEmbeddedResource{
					Resource: agent.EmbeddedResource{
						URI: "file:///note.txt", MIMEType: new("text/plain"),
						Text: new("original"), Blob: new("Zml4dHVyZSBibG9i"),
					},
					Annotations: a,
				}}
			},
			mutate: func(b agent.ContentBlock) *agent.Annotations {
				resource := &b.EmbeddedResource.Resource
				resource.URI = "file:///changed"
				*resource.MIMEType = "text/html"
				*resource.Text = "changed"
				*resource.Blob = "changed"
				return b.EmbeddedResource.Annotations
			},
		},
		{
			name: "resource link",
			block: func(a *agent.Annotations) agent.ContentBlock {
				return agent.ContentBlock{ResourceLink: &agent.ContentBlockResourceLink{
					URI: "file:///note.txt", Name: "note.txt", MIMEType: new("text/plain"), Title: new("Note"),
					Description: new("Original note"), Size: new(int64(12)), Annotations: a,
					Icons: []agent.ResourceIcon{{
						Src: "file:///icon.png", MIMEType: new("image/png"), Sizes: []string{"16x16"}, Theme: new("dark"),
					}},
				}}
			},
			mutate: func(b agent.ContentBlock) *agent.Annotations {
				link := b.ResourceLink
				link.Name = "changed"
				*link.MIMEType = "text/html"
				*link.Title = "changed"
				*link.Description = "changed"
				*link.Size = 24
				link.Icons[0].Src = "file:///changed.png"
				*link.Icons[0].MIMEType = "image/svg+xml"
				link.Icons[0].Sizes[0] = "32x32"
				*link.Icons[0].Theme = "light"
				return link.Annotations
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			event := func() agent.Event {
				when := time.Date(2026, 11, 10, 9, 30, 0, 123, time.UTC)
				block := tt.block(&agent.Annotations{
					Audience: []string{"user", "assistant"}, Priority: new(0.5), LastModified: new(when),
				})
				return agent.Event{
					EventID: "event-a", SessionID: "session-a", ItemID: "item-a", Time: when,
					Payload: agent.InteractionRequestedPayload{
						Interaction: "ref-a", Blocking: true,
						Request: agent.InteractionRequest{
							Kind:    agent.InteractionPermission,
							Options: []agent.PermissionOption{{OptionID: "allow-once"}},
							Content: []agent.ContentBlock{block},
						},
					},
				}
			}
			original, want := event(), event()
			copied := CopyInteractionRequested(original)
			require.Equal(t, want, copied)

			payload, ok := copied.Payload.(agent.InteractionRequestedPayload)
			require.True(t, ok)
			a := tt.mutate(payload.Request.Content[0])
			require.NotNil(t, a)
			a.Audience[0] = "changed"
			*a.Priority = 1
			*a.LastModified = time.Time{}
			assert.Equal(t, want, original, "content branch and annotation mutations must be isolated")

			payload.Request.Content[0] = agent.ContentBlock{}
			payload.Request.Options[0].OptionID = "changed"
			assert.Equal(t, want, original)
			assert.Equal(t, want, CopyInteractionRequested(original))
		})
	}
}

func TestCopyInteractionRequestedJSON(t *testing.T) {
	tests := []struct {
		name   string
		object func() map[string]any
		mutate func(*testing.T, map[string]any)
	}{
		{name: "nil", object: func() map[string]any { return nil }},
		{
			name: "empty", object: func() map[string]any { return map[string]any{} },
			mutate: func(_ *testing.T, m map[string]any) { m["changed"] = true },
		},
		{
			name: "nested JSON values and typed containers",
			object: func() map[string]any {
				return map[string]any{
					"properties": map[string]any{
						"items":  []any{map[string]any{"raw": json.RawMessage(`{"original":true}`)}, nil, "text"},
						"nilMap": map[string]any(nil), "emptyMap": map[string]any{},
						"nilList": []any(nil), "emptyList": []any{},
						"nilRaw": json.RawMessage(nil), "emptyRaw": json.RawMessage{},
					},
				}
			},
			mutate: func(t *testing.T, m map[string]any) {
				t.Helper()
				properties, ok := m["properties"].(map[string]any)
				require.True(t, ok)
				items, ok := properties["items"].([]any)
				require.True(t, ok)
				item, ok := items[0].(map[string]any)
				require.True(t, ok)
				raw, ok := item["raw"].(json.RawMessage)
				require.True(t, ok)
				raw[0] = '['
				item["added"] = true
				items[1] = "changed"
				properties["emptyList"] = []any{"changed"}
				empty, ok := properties["emptyMap"].(map[string]any)
				require.True(t, ok)
				empty["added"] = true
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			event := func() agent.Event {
				return agent.Event{
					Payload: agent.InteractionRequestedPayload{
						Interaction: "ref-a",
						Request: agent.InteractionRequest{
							Kind: agent.InteractionForm, RequestedSchema: tt.object(),
						},
					},
					Meta: tt.object(),
				}
			}
			original, want := event(), event()
			copied := CopyInteractionRequested(original)
			require.Equal(t, want, copied)

			if tt.mutate != nil {
				payload, ok := copied.Payload.(agent.InteractionRequestedPayload)
				require.True(t, ok)
				tt.mutate(t, payload.Request.RequestedSchema)
				tt.mutate(t, copied.Meta)
			}
			assert.Equal(t, want, original)
			assert.Equal(t, want, CopyInteractionRequested(original))
		})
	}
}
