package catalog

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/data"
)

func TestAntigravityMediaPlanBindsExactBytesAndMIME(t *testing.T) {
	for _, media := range []struct {
		caseID, blockType, mimeType, contentKey, digest string
	}{
		{"SDK-CASE-052", "audio", "audio/wav", "data", "7b0d810025c3b0111b9acab97a5c3c03da11c69edd267a694f3433f5dcaf523c"},
		{"SDK-CASE-063", "resource", "application/pdf", "blob", "76822c74862c4a2d758e3da2944474b906548e7e0236494a2b07477b4b0ce98c"},
		{"SDK-CASE-064", "resource", "video/mp4", "blob", "4fbdd8565ed570bae8cab631926b05cc8f4ae2bf4390889bb43da65bb182d1ef"},
	} {
		t.Run(media.caseID, func(t *testing.T) {
			plan, err := Load(data.Scenarios(), Selection{Provider: "antigravity", Case: media.caseID, Model: "gemini-3.1-pro"})
			require.NoError(t, err)
			require.NoError(t, CheckLiveBinding(plan))
			parameters := tool.Obj(tool.Obj(plan["scenario"])["parameters"])
			assert.Equal(t, media.digest, tool.Obj(parameters["antigravityMedia"])["sha256"])
			attachments := tool.Array(parameters["antigravityPromptAttachments"])
			require.Len(t, attachments, 1)
			body := tool.Obj(attachments[0])
			assert.Equal(t, media.blockType, body["type"])
			if media.blockType == "resource" {
				body = tool.Obj(body["resource"])
				assert.NotContains(t, body, "text")
			}
			assert.Equal(t, media.mimeType, body["mimeType"])
			bytes, err := base64.StdEncoding.Strict().DecodeString(tool.Str(body[media.contentKey]))
			require.NoError(t, err)
			assert.Equal(t, media.digest, tool.DigestBytes(bytes))
		})
	}
}
