package lifecycle

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

func TestRecordAllocationFailureRemovesPreparedOverlayAuthentication(t *testing.T) {
	fixtureDir := prepareRecordTransactionFixture(t)
	var fixture tool.Object
	require.NoError(t, tool.ReadJSON(FixturePath(fixtureDir), &fixture))
	tool.Obj(tool.Obj(fixture["routes"])["record"])["connections"] = []any{}
	require.NoError(t, writeAtomic(FixturePath(fixtureDir), fixture))
	var index tool.Object
	require.NoError(t, tool.ReadJSON(IndexPath(fixtureDir), &index))
	fixtureHash, err := tool.FileDigest(FixturePath(fixtureDir))
	require.NoError(t, err)
	index["fixtureSha256"] = fixtureHash
	require.NoError(t, writeAtomic(IndexPath(fixtureDir), index))

	privateAuthentication := filepath.Join(fixtureDir, "runtime", "private-config", "auth.json")
	require.FileExists(t, privateAuthentication)
	_, err = createTransactionLocked(fixtureDir, "record", []string{"--fixture-dir", fixtureDir}, nil, 0, 0, nil, nil)
	require.ErrorContains(t, err, "route does not declare connection")

	overlays, err := filepath.Glob(filepath.Join(fixtureDir, "runtime", "executions", "*"))
	require.NoError(t, err)
	require.Empty(t, overlays)
	_, err = os.Stat(privateAuthentication)
	require.NoError(t, err)
}
