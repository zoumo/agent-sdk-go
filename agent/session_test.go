package agent_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestInputResultValuesAreStable(t *testing.T) {
	assert.Equal(t, agent.InputApplied, agent.InputResult("applied"))
	assert.Equal(t, agent.InputNotApplied, agent.InputResult("not_applied"))
}
