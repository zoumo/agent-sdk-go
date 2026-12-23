package record

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestAgentRecordForwardsProxyWithoutFilteringOutput(t *testing.T) {
	root := t.TempDir()
	agent, _, env := conformance.IsolatedCommands(t, root, "codex")
	const proxy = "http://example:synthetic-marker@proxy.invalid:8181"
	env = append(env, "https_proxy="+proxy, "NO_PROXY=*")
	fixture := conformance.PrepareFixture(t, env, "--plan", conformance.WriteConsumerPlan(t, root, "proxy"))
	require.NotContains(t, string(conformance.ReadAllFiles(t, fixture)), proxy)
	const script = `#!/bin/sh
IFS= read -r line
[ "$NO_PROXY" = '*' ] || exit 1
printf '%s\n' "$https_proxy" >&2
printf '{"id":1,"result":"synthetic-marker"}\n'
`
	require.NoError(t, os.WriteFile(agent, []byte(script), 0o700))
	recorded, result := conformance.RunAgentResult(t, env, fixture, conformance.RequestOne, "record", "--cmd", agent, "--", "app-server", "--listen", "stdio://")
	require.Zero(t, recorded.Code, recorded.Stderr)
	require.JSONEq(t, `{"id":1,"result":"synthetic-marker"}`, recorded.Stdout)
	material := conformance.FixtureMaterialRoot(t, fixture, conformance.Obj(result["material"]))
	require.Equal(t, proxy+"\n", string(conformance.ReadFile(t, filepath.Join(material, "raw", "stderr.raw"))))
}
