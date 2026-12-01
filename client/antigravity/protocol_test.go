package antigravity

import (
	"testing"

	"github.com/ironpark/acp-go/acp1"
	"github.com/stretchr/testify/assert"
)

func TestACPProtocolVersion(t *testing.T) {
	assert.Equal(t, 1, acp1.ProtocolVersion)
}
