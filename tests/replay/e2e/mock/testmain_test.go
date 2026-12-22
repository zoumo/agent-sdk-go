package mock

import (
	"os"
	"testing"

	"github.com/zoumo/agent-sdk-go/tests/replay/e2e/internal/conformance"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "app-server":
			os.Exit(mockTestAgent())
		}
	}
	conformance.Run(m)
}
