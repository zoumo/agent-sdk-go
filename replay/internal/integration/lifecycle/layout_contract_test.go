package lifecycle_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	. "github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

func TestPreparedFixtureResolvesFixedLayoutAndOmitsMachineLocalPaths(t *testing.T) {
	fixtureDir := prepareRecordTransactionFixture(t)
	canonical, err := filepath.EvalSymlinks(fixtureDir)
	require.NoError(t, err)
	fixture, err := OpenFixture(fixtureDir)
	require.NoError(t, err)
	require.Equal(t, BaselineWorkspace(canonical), fixture.Workspace)
	require.Equal(t, RouteWorkspace(canonical, "mock"), fixture.Routes["mock"].Workspace)
	require.Equal(t, RouteRoot(canonical, "mock"), filepath.Dir(fixture.Routes["mock"].Workspace))

	var descriptor tool.Object
	require.NoError(t, tool.ReadJSON(filepath.Join(fixtureDir, "fixture.json"), &descriptor))
	require.EqualValues(t, 7, descriptor["schemaVersion"])
	for _, key := range []string{"resourceRoot", "workspace", "home", "config", "tmp"} {
		require.NotContains(t, descriptor, key)
	}
	toolIdentity := tool.Obj(descriptor["tool"])
	require.NotContains(t, toolIdentity, "command")
	require.NotContains(t, toolIdentity, "args")
}
