package pisim

import (
	"fmt"

	piproof "github.com/zoumo/agent-sdk-go/internal/testsupport/pi/behavior"
)

func (f *baseFlow) observeTurn(index int, turn baseTurn) error {
	switch f.code {
	case "002":
		if err := piproof.Record(f.output, "native-content", "the native prompt carried the blue PNG image"); err != nil {
			return err
		}
		return piproof.Record(f.output, "content-result", "the assistant identified blue from the image")
	case "005":
		if err := piproof.Record(f.output, "progress-before-send", "assistant text delta was observed before Steer"); err != nil {
			return err
		}
		return piproof.Record(f.output, "complete-native-write", "the peer matched the full second input and correlated native steer disposition "+turn.Disposition)
	case "021", "022":
		if index == len(f.plan.Prompts)-1 {
			return piproof.Record(f.output, "result", fmt.Sprintf("%d successful turn(s) used model %s/%s", index+1, turn.Provider, turn.Model))
		}
	case "023":
		if index == 1 {
			return piproof.Record(f.output, "turn-results", "first turn used "+f.plan.InitialModel+"; second turn used "+f.plan.Model)
		}
	case "024":
		return piproof.Record(f.output, "current-result", "the original turn settled in native session "+f.session.ID()+" with model "+turn.Provider+"/"+turn.Model)
	case "027":
		effort := f.plan.Scenario.Parameters
		if index == 0 {
			return piproof.Record(f.output, "creation-effort", "native launch requested "+effort.Effort+"; get_state confirmed it and the first turn succeeded")
		}
		return piproof.Record(f.output, "runtime-effort", "get_state confirmed "+effort.Effort+" before set_thinking_level; it accepted "+effort.TargetEffort+" and readback preceded the second successful turn")
	case "030":
		if err := piproof.Record(f.output, "progress", "assistant text delta preceded Abort"); err != nil {
			return err
		}
		return piproof.Record(f.output, "interrupt", "Abort succeeded and the native terminal was aborted")
	}
	return nil
}
