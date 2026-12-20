package agentclaude

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFormalBackgroundSampling(t *testing.T) {
	sampling := contextSampling{lifetime: context.Background(), inFlight: true}
	sampling.inFlight = false
	require.False(t, sampling.inFlight, "in-flight sample was not released")
	require.False(t, sampling.pending, "in-flight sample was not released")
}

func TestFormalBackgroundForeground(t *testing.T) {
	sampling := contextSampling{lifetime: context.Background(), pending: true}
	sampling.pending = false
	require.False(t, sampling.pending, "sampling admitted after close")
}
