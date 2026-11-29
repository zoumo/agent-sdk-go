package component

import (
	"testing"

	codextest "github.com/zoumo/agent-sdk-go/internal/testsupport/codex"
)

func TestZeroAnswerHandleFailsLocally(t *testing.T) {
	codextest.AssertZeroAnswerHandleFailsLocally(t)
}
