package lifecycle

import (
	"testing"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestMain(m *testing.M) { conformance.Run(m) }
