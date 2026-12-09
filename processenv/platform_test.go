package processenv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWindowsProcessEnvironmentPrecedence(t *testing.T) {
	dir := t.TempDir()
	first, second := filepath.Join(dir, "first.env"), filepath.Join(dir, "second.env")
	require.NoError(t, os.WriteFile(first, []byte("PROBE='first'\n"), 0o600))
	require.NoError(t, os.WriteFile(second, []byte("Probe='second'\n"), 0o600))

	declaration := Complete([]string{"Probe=base"})
	declaration.EnvFrom = []ImportSource{{FileRef: &FileRef{Path: first}}, {FileRef: &FileRef{Path: second}}}
	windowsRules := processRules(true)
	resolved, err := declaration.resolve(nil, windowsRules)
	require.NoError(t, err)
	require.Equal(t, []string{"Probe=base", "Probe=second"}, resolved.Entries())

	declaration.Env = []NamedValue{Literal("PROBE", "")}
	resolved, err = declaration.resolve(nil, windowsRules)
	require.NoError(t, err)
	require.Equal(t, []string{"Probe=base", "PROBE="}, resolved.Entries())

	mcpValues, err := new(Resolver).Resolve(EnvRules(), declaration.Env, declaration.EnvFrom)
	require.NoError(t, err)
	require.Equal(t, []NamedValue{Literal("PROBE", ""), Literal("Probe", "second")}, mcpValues)

	require.NoError(t, os.WriteFile(first, []byte("PROBE='first'\nProbe='duplicate'\n"), 0o600))
	_, err = declaration.resolve(nil, windowsRules)
	require.ErrorContains(t, err, "duplicate name in one file")
}

func TestWindowsLaunchDoesNotAddHostSystemRoot(t *testing.T) {
	t.Setenv("SYSTEMROOT", "ambient")
	empty, err := Complete(nil).Resolve(nil)
	require.NoError(t, err)
	require.Equal(t, []string{}, empty.Entries())
	_, err = empty.launchEntries(true)
	var validation *ValidationError
	require.ErrorAs(t, err, &validation)
	require.Equal(t, "systemroot_required", validation.Reason)
	require.NotContains(t, err.Error(), "ambient")

	for _, value := range []string{"selected", ""} {
		resolved, err := Complete([]string{"SystemRoot=" + value}).Resolve(nil)
		require.NoError(t, err)
		entries, err := resolved.launchEntries(true)
		require.NoError(t, err)
		require.Equal(t, []string{"SystemRoot=" + value}, entries)
		actual, ok := resolved.lookupEnv("SYSTEMROOT", strings.ToLower)
		require.True(t, ok)
		require.Equal(t, value, actual)
	}
}
