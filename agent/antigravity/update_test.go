package antigravity

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestProjectedBlockMatchesContentCodec(t *testing.T) {
	for name, raw := range map[string]string{
		"empty text":          `{"text":"","type":"text"}`,
		"escapes":             `{ "type":"text","text":"\u4e2d\n\t\\\""}`,
		"annotations":         `{"text":"ok","type":"text","annotations":{"audience":["user"]}}`,
		"invalid annotations": `{"text":"bad","type":"text","annotations":{"priority":2}}`,
		"image":               `{"type":"image","data":"YQ==","mimeType":"image/png"}`,
		"null":                `{"type":"text","text":null}`,
		"missing":             `{"type":"text"}`,
		"extension":           `{"text":"hi","type":"text","extra":42}`,
		"unknown":             `{"text":"hi","type":"future"}`,
		"mixed case":          `{"Type":"text","TEXT":"hi"}`,
		"duplicate":           `{"type":"text","text":"a","text":"b"}`,
		"wrong type":          `{"type":"text","text":1}`,
		"trailing":            `{"type":"text","text":"hi"}{}`,
	} {
		t.Run(name, func(t *testing.T) {
			var want agent.ContentBlock
			var got projectedBlock
			expected := json.Unmarshal([]byte(raw), &want)
			err := got.UnmarshalJSON([]byte(raw))
			if expected != nil {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, want, got.ContentBlock)
		})
	}
}
