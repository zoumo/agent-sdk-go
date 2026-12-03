package pisim

import (
	"encoding/json"

	piproof "github.com/zoumo/agent-sdk-go/internal/testsupport/pi/behavior"
)

func recordPiToolDecision(output *json.Encoder, code string, expected extensionInteraction) error {
	if err := piproof.Record(output, "request", "the native blocking request named "+expected.detail+" and matched the original tool call"); err != nil {
		return err
	}
	switch code {
	case "010":
		if err := piproof.Record(output, "allow", "the SDK sent Allow to the original interaction, rejected an unrelated handle, and observed it close"); err != nil {
			return err
		}
		if err := piproof.Record(output, "command-result", "the matching bash call returned exit code zero and "+expected.result); err != nil {
			return err
		}
		return piproof.Record(output, "task-result", "the assistant replied and settled after the approved result")
	case "011":
		if err := piproof.Record(output, "deny", "the SDK sent Deny to the original interaction, rejected an unrelated handle, and observed it close"); err != nil {
			return err
		}
		return piproof.Record(output, "outcome", "the original command returned the extension denial with no execution duration; the assistant continued and settled")
	default:
		choice := "Allow"
		if expected.denied {
			choice = "Deny"
		}
		if err := piproof.Record(output, "decision", "the SDK sent "+choice+" to the original request and observed it close"); err != nil {
			return err
		}
		return piproof.Record(output, "side-effect", "the matching file write returned "+expected.result+" and the task settled")
	}
}
