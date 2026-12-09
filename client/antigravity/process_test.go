//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package antigravity

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestSubprocessShutdown(t *testing.T) {
	for _, tc := range []struct {
		name  string
		onEOF string
	}{
		{"graceful", `printf '%s' closed > "$TEST_CLOSED"`},
		{"forced", `while :; do :; done`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cmd := filepath.Join(dir, "fake-agy")
			argsFile, envFile, closedFile := filepath.Join(dir, "args"), filepath.Join(dir, "env"), filepath.Join(dir, "closed")
			script := `#!/bin/sh
printf '%s\n' "$@" > "$TEST_ARGS"
printf '%s' "$TEST_INHERITED" > "$TEST_ENV"
IFS= read -r line || exit 2
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
while IFS= read -r line; do :; done
` + tc.onEOF + "\n"
			require.NoError(t, os.WriteFile(cmd, []byte(script), 0o700))
			t.Setenv("TEST_INHERITED", "host")
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			client, err := Start(ctx, ProcessOptions{
				Command: cmd, Cwd: dir, Sandbox: true, DangerouslySkipPermissions: true,
				AddDirs:   []string{filepath.Join(dir, "one"), filepath.Join(dir, "two")},
				GeminiDir: filepath.Join(dir, "gemini"), DisableTelemetry: true, LogFile: filepath.Join(dir, "log"),
				Env:             processenv.Declaration{}.WithOverrides("TEST_ARGS="+argsFile, "TEST_ENV="+envFile, "TEST_CLOSED="+closedFile, "TEST_INHERITED=child"),
				ShutdownTimeout: 100 * time.Millisecond,
			})
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, client.Close()) })
			_, err = client.Initialize(ctx, nil)
			require.NoError(t, err)
			cancel()
			select {
			case <-client.Done():
				t.Fatal("startup context closed the subprocess")
			default:
			}

			require.NoError(t, client.Close())
			require.NotNil(t, client.process.cmd.ProcessState)
			args, err := os.ReadFile(argsFile)
			require.NoError(t, err)
			assert.Equal(t, []string{
				"acp", "--sandbox", "--dangerously-skip-permissions", "--disable-telemetry",
				"--add-dir", filepath.Join(dir, "one"), "--add-dir", filepath.Join(dir, "two"),
				"--gemini-dir", filepath.Join(dir, "gemini"), "--log-file", filepath.Join(dir, "log"),
			}, strings.Split(strings.TrimSuffix(string(args), "\n"), "\n"))
			env, err := os.ReadFile(envFile)
			require.NoError(t, err)
			assert.Equal(t, "child", string(env))
			assert.Equal(t, "host", os.Getenv("TEST_INHERITED"))
			if tc.name == "graceful" {
				data, err := os.ReadFile(closedFile)
				require.NoError(t, err)
				assert.Equal(t, "closed", string(data))
				assert.True(t, client.process.cmd.ProcessState.Success())
			} else {
				assert.False(t, client.process.cmd.ProcessState.Success())
			}
		})
	}
}

func TestSubprocessRedactsStartupErrors(t *testing.T) {
	_, err := Start(t.Context(), ProcessOptions{Command: filepath.Join(t.TempDir(), "sensitive-example")})
	require.ErrorIs(t, err, ErrProcess)
	assert.NotContains(t, err.Error(), "sensitive-example")

	_, err = Start(t.Context(), ProcessOptions{Env: processenv.Declaration{}.WithOverrides("invalid-sensitive-example")})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "sensitive-example")
}

func TestSubprocessReplacesEnvironmentWithoutEntries(t *testing.T) {
	t.Setenv("SDK_AGY_TEST_HOST_ONLY", "present")
	dir := t.TempDir()
	command := filepath.Join(dir, "fake-agy")
	require.NoError(t, os.WriteFile(command, []byte(`#!/bin/sh
test -z "${SDK_AGY_TEST_HOST_ONLY+x}" || exit 3
IFS= read -r line || exit 2
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
while IFS= read -r line; do :; done
`), 0o700))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client, err := Start(ctx, ProcessOptions{Command: command, Cwd: dir, Env: processenv.Complete(nil)})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, client.Close()) })
	_, err = client.Initialize(ctx, nil)
	require.NoError(t, err)
}
