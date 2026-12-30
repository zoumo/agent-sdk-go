package modelcatalogtest

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func CheckRejectedID(t *testing.T, ctx context.Context, core interface {
	agent.Core
	agent.ModelLister
}, options agent.ListModelsOptions, invalidID string,
) {
	t.Helper()
	catalog, err := core.ListModels(ctx, options)
	assert.Equal(t, agent.ModelCatalog{}, catalog)
	var failure *agent.Error
	if assert.ErrorAs(t, err, &failure) {
		assert.Equal(t, agent.ErrorUnavailable, failure.Code)
		assert.Equal(t, agent.ErrorReasonListModelsUnavailable, failure.Reason)
		var cause *agent.Error
		if assert.ErrorAs(t, failure.Cause, &cause) {
			assert.Equal(t, agent.ErrorInvalidArgument, cause.Code)
			assert.Equal(t, agent.ErrorReasonConfigValueContainsNUL, cause.Reason)
		}
	}

	session, err := core.Open(ctx, agent.OpenOptions{Cwd: t.TempDir(), Config: agent.SessionConfig{Model: invalidID}})
	assert.Nil(t, session)
	var rejected *agent.Error
	require.ErrorAs(t, err, &rejected)
	assert.Equal(t, agent.ErrorInvalidArgument, rejected.Code)
	assert.Equal(t, agent.ErrorReasonConfigValueContainsNUL, rejected.Reason)
}
