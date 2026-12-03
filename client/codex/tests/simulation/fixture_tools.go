package codexsim

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/zoumo/agent-sdk-go/client/codex"
)

func answerCodexFixtureTool(ctx context.Context, request *codex.IncomingRequest, workspace string, recorded json.RawMessage) error {
	var params struct {
		Tool      string
		Arguments struct{ Path, Text string }
	}
	if err := json.Unmarshal(request.Params(), &params); err != nil {
		return err
	}
	var result string
	switch params.Tool {
	case "fixture_read":
		if filepath.Base(params.Arguments.Path) != "numbers.txt" {
			return errors.New("fixture_read did not name numbers.txt")
		}
		content, err := os.ReadFile(filepath.Join(workspace, "numbers.txt"))
		if err != nil {
			return err
		}
		result = string(content)
	case "fixture_write":
		if filepath.Base(params.Arguments.Path) != "summary.txt" ||
			(params.Arguments.Text != "sum=42" && params.Arguments.Text != "sum=42\n") {
			return errors.New("fixture_write did not supply the calculated result")
		}
		path := filepath.Join(workspace, "summary.txt")
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		_, writeErr := file.WriteString(params.Arguments.Text)
		if err := errors.Join(writeErr, file.Close()); err != nil {
			return err
		}
		written, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if string(written) != params.Arguments.Text {
			return errors.New("fixture_write did not persist the calculated result")
		}
		result = "written"
	default:
		return request.Handle().Answer(ctx, recorded)
	}
	return request.Handle().Answer(ctx, map[string]any{
		"contentItems": []map[string]string{{"type": "inputText", "text": result}},
		"success":      true,
	})
}
