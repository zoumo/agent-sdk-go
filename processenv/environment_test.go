package processenv_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/mcp"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestAgentAndMCPEnvironmentDeclarations(t *testing.T) {
	const opaque = "marker-${NOT_EXPANDED}"
	dir := t.TempDir()
	defaults := filepath.Join(dir, "defaults.env")
	override := filepath.Join(dir, "override.env")
	malformed := filepath.Join(dir, "malformed.env")
	require.NoError(t, os.WriteFile(defaults, []byte("IMPORT='first'\nEMPTY='default'\nOPAQUE='"+opaque+"'\n"), 0o600))
	require.NoError(t, os.WriteFile(override, []byte("IMPORT='last'\nEMPTY='last'\n"), 0o600))
	require.NoError(t, os.WriteFile(malformed, []byte("BAD=\""+opaque+"\"\n"), 0o600))
	fileImport := func(path string) processenv.ImportSource {
		return processenv.ImportSource{FileRef: &processenv.FileRef{Path: path}}
	}
	fromKey := func(path, key string) processenv.NamedValue {
		return processenv.NamedValue{Name: "KEY", ValueFrom: &processenv.ValueSource{
			FileKeyRef: &processenv.FileKeyRef{Path: path, Key: key},
		}}
	}
	valid := processenv.Declaration{
		Env:     []processenv.NamedValue{processenv.Literal("EMPTY", ""), processenv.Literal("EXPLICIT", "literal"), fromKey(defaults, "OPAQUE")},
		EnvFrom: []processenv.ImportSource{fileImport(defaults), fileImport(override)},
	}
	desired := map[string]string{"IMPORT": "last", "EMPTY": "", "EXPLICIT": "literal", "OPAQUE": opaque, "KEY": opaque}
	for _, tc := range []struct {
		name        string
		declaration processenv.Declaration
		diagnostic  string
	}{
		{name: "success", declaration: valid},
		{name: "missing key", declaration: processenv.Declaration{Env: []processenv.NamedValue{fromKey(defaults, "ABSENT")}}, diagnostic: "missing file key"},
		{name: "missing file", declaration: processenv.Declaration{EnvFrom: []processenv.ImportSource{fileImport(filepath.Join(dir, opaque))}}, diagnostic: "unreadable or invalid file"},
		{name: "malformed file", declaration: processenv.Declaration{EnvFrom: []processenv.ImportSource{fileImport(malformed)}}, diagnostic: "unreadable or invalid file"},
		{name: "duplicate explicit entries", declaration: processenv.Declaration{Env: []processenv.NamedValue{
			processenv.Literal("DUP", opaque), processenv.Literal("DUP", opaque),
		}}, diagnostic: "duplicate name"},
		{name: "invalid literal", declaration: processenv.Declaration{Env: []processenv.NamedValue{
			processenv.Literal("TOKEN", opaque+"\x00"),
		}}, diagnostic: "invalid character"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot, processErr := tc.declaration.Resolve([]string{"BASE=inherited", "IMPORT=base", "EMPTY=base"})
			servers, mcpErr := mcp.ResolveServers([]mcp.Server{{
				Name: "fixture", Transport: mcp.TransportStdio, Command: "/fixture",
				Env: tc.declaration.Env, EnvFrom: tc.declaration.EnvFrom,
			}}, nil)
			if tc.diagnostic != "" {
				for _, err := range []error{processErr, mcpErr} {
					require.ErrorContains(t, err, tc.diagnostic)
					require.NotContains(t, err.Error(), opaque)
				}
				return
			}
			require.NoError(t, processErr)
			require.NoError(t, mcpErr)
			mcpEnv, err := mcp.LiteralValues(servers[0].Env)
			require.NoError(t, err)
			require.Equal(t, desired, mcpEnv)
			for name, value := range desired {
				actual, ok := snapshot.LookupEnv(name)
				require.True(t, ok)
				require.Equal(t, value, actual)
			}
			base, ok := snapshot.LookupEnv("BASE")
			require.True(t, ok)
			require.Equal(t, "inherited", base)
			require.NotContains(t, mcpEnv, "BASE")
		})
	}
}

func TestEnvironmentSnapshotDoesNotReadHostOrFilesAgain(t *testing.T) {
	t.Setenv("SDK_SNAPSHOT_HOST", "before")
	path := filepath.Join(t.TempDir(), "environment")
	require.NoError(t, os.WriteFile(path, []byte("SDK_SNAPSHOT_FILE='before'\n"), 0o600))
	declaration := processenv.Declaration{EnvFrom: []processenv.ImportSource{{FileRef: &processenv.FileRef{Path: path}}}}
	first, err := declaration.Resolve(nil)
	require.NoError(t, err)
	t.Setenv("SDK_SNAPSHOT_HOST", "after")
	require.NoError(t, os.WriteFile(path, []byte("SDK_SNAPSHOT_FILE='after'\n"), 0o600))
	second, err := declaration.Resolve([]string{})
	require.NoError(t, err)
	require.Equal(t, []string{"SDK_SNAPSHOT_FILE=after"}, second.Entries())
	require.NoError(t, os.Remove(path))
	reused, err := first.Declaration().ResolveForDir(t.TempDir())
	require.NoError(t, err)
	require.Equal(t, first.Entries(), reused.Entries())
	entries := first.Entries()
	require.Contains(t, entries, "SDK_SNAPSHOT_HOST=before")
	require.Contains(t, entries, "SDK_SNAPSHOT_FILE=before")
	entries[len(entries)-1] = "SDK_SNAPSHOT_FILE=mutated"
	actual, ok := first.LookupEnv("SDK_SNAPSHOT_FILE")
	require.True(t, ok)
	require.Equal(t, "before", actual)
}

func TestCompleteEnvironmentDistinguishesEmptyFromInherited(t *testing.T) {
	t.Setenv("SDK_COMPLETE_HOST_ONLY", "ambient")
	dir := t.TempDir()
	inherited, err := (processenv.Declaration{}).ResolveForDir(dir)
	require.NoError(t, err)
	require.Equal(t, (&exec.Cmd{Dir: dir}).Environ(), inherited.Entries())
	empty, err := processenv.Complete(nil).ResolveForDir(dir)
	require.NoError(t, err)
	require.Equal(t, []string{}, empty.Entries())

	input := []string{"KEY=original"}
	declaration := processenv.Complete(input)
	input[0] = "KEY=changed"
	require.Equal(t, []string{"KEY=original"}, declaration.Entries())
	resolved, err := declaration.WithOverrides("KEY=").Resolve(nil)
	require.NoError(t, err)
	value, ok := resolved.LookupEnv("KEY")
	require.True(t, ok)
	require.Empty(t, value)
}

func TestResolverRejectsInvalidReferencesAndRules(t *testing.T) {
	var resolver processenv.Resolver
	_, err := resolver.Resolve(processenv.EnvRules(), nil, []processenv.ImportSource{{}})
	require.ErrorContains(t, err, "requires a fileRef")
	_, err = resolver.Resolve(processenv.Rules{}, nil, nil)
	require.ErrorContains(t, err, "require key, name, and value rules")
}
