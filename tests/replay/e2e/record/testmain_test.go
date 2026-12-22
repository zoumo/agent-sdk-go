package record

import (
	"os"
	"testing"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "record-driver-substitute":
			os.Exit(recordDriverSubstitute(os.Args[2:]))
		case "record-verify-driver-substitute":
			os.Exit(recordVerifyDriverSubstitute(os.Args[2:]))
		case "record-agent-substitute":
			os.Exit(recordAgentSubstitute(os.Args[2:]))
		}
	}
	conformance.Run(m)
}
