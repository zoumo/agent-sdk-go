package catalog

import (
	"encoding/base64"
	"fmt"
	"io/fs"
	"path"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

func bindAntigravityMedia(source fs.FS, parameters tool.Object) error {
	value, ok := parameters["antigravityMedia"]
	if !ok {
		return nil
	}
	media := tool.Obj(value)
	file, mimeType := tool.Str(media["file"]), tool.Str(media["mimeType"])
	if !fs.ValidPath(file) || file == "." || path.Base(file) != file {
		return fmt.Errorf("invalid Antigravity media filename %q", file)
	}
	data, err := fs.ReadFile(source, "bindings/antigravity-media/"+file)
	if err != nil {
		return err
	}
	blob := base64.StdEncoding.EncodeToString(data)
	var attachment tool.Object
	switch mimeType {
	case "audio/wav":
		attachment = tool.Object{"type": "audio", "mimeType": mimeType, "data": blob}
	case "application/pdf", "video/mp4":
		attachment = tool.Object{"type": "resource", "resource": tool.Object{
			"uri": "fixture://attachment/" + file, "mimeType": mimeType, "blob": blob,
		}}
	default:
		return fmt.Errorf("unsupported Antigravity media MIME %q", mimeType)
	}
	media["sha256"] = tool.DigestBytes(data)
	parameters["antigravityPromptAttachments"] = []any{attachment}
	return nil
}
