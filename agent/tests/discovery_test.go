//go:build darwin || linux

package agent_test

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/antigravity"
	claude "github.com/zoumo/agent-sdk-go/agent/claude"
	codex "github.com/zoumo/agent-sdk-go/agent/codex"
	opencode "github.com/zoumo/agent-sdk-go/agent/opencode"
	pi "github.com/zoumo/agent-sdk-go/agent/pi"
)

func TestDiscoverProviders(t *testing.T) {
	for _, test := range []struct {
		command string
		find    func(context.Context, agent.DiscoverOptions) (agent.Installation, error)
		output  string
		version string
		old     string
		future  string
	}{
		{"codex", codex.Discover, "codex-cli 0.179.0", "0.179.0", "codex-cli 0.178.9", "codex-cli 9.2.3"},
		{"claude", claude.Discover, "2.1.341 (Claude Code)", "2.1.341", "2.1.340 (Claude Code)", "9.2.3 (Claude Code)"},
		{"agy", antigravity.Discover, "1.6.1", "1.6.1", "1.6.0", "9.2.3"},
		{"pi", pi.Discover, "1.10.0", "1.10.0", "1.9.99", "9.2.3"},
		{"opencode", opencode.Discover, "2.6.4", "2.6.4", "", "9.2.3"},
	} {
		t.Run(test.command, func(t *testing.T) {
			first, second := t.TempDir(), t.TempDir()
			marker := filepath.Join(first, "started")
			program := filepath.Join(first, test.command)
			writeDiscoveryCLI(t, first, test.command, fmt.Sprintf("echo called >> %q\nprintf '%%s\\n' %q\n", marker, test.output))
			writeDiscoveryCLI(t, second, test.command, "exit 45\n")
			t.Setenv("PATH", first+":"+second)
			ctx := t.Context()

			found, err := test.find(ctx, agent.DiscoverOptions{PathOnly: true})
			require.NoError(t, err)
			require.Equal(t, agent.Installation{Executable: program}, found)
			require.NoFileExists(t, marker)

			found, err = test.find(ctx, agent.DiscoverOptions{})
			if test.command == "agy" && (runtime.GOOS != "darwin" || runtime.GOARCH != "arm64") {
				requireDiscoveryFailure(t, found, err, agent.ErrorUnsupported, "discovery_unsupported_platform")
				require.NoFileExists(t, marker)
				return
			}
			require.NoError(t, err)
			require.Equal(t, agent.Installation{Executable: program, Version: test.version}, found)
			calls, err := os.ReadFile(marker)
			require.NoError(t, err)
			require.Equal(t, "called\n", string(calls))

			writeDiscoveryCLI(t, first, test.command, fmt.Sprintf("printf '%%s\\n' %q\n", test.future))
			found, err = test.find(ctx, agent.DiscoverOptions{})
			require.NoError(t, err)
			require.Equal(t, "9.2.3", found.Version)

			if test.old != "" {
				writeDiscoveryCLI(t, first, test.command, fmt.Sprintf("printf '%%s\\n' %q\n", test.old))
				found, err = test.find(ctx, agent.DiscoverOptions{})
				requireDiscoveryFailure(t, found, err, agent.ErrorUnsupported, "discovery_unsupported_version")
			} else {
				writeDiscoveryCLI(t, first, test.command, "echo 2.6.3\n")
				found, err = test.find(ctx, agent.DiscoverOptions{})
				require.NoError(t, err)
				require.Equal(t, "2.6.3", found.Version)
			}
		})
	}
}

func TestDiscoverPathTrust(t *testing.T) {
	t.Run("missing and nonexecutable are skipped", func(t *testing.T) {
		empty, nonexecutable, good := t.TempDir(), t.TempDir(), t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(nonexecutable, "codex"), nil, 0o600))
		t.Setenv("PATH", empty+":"+nonexecutable)
		found, err := codex.Discover(t.Context(), agent.DiscoverOptions{})
		require.ErrorIs(t, err, fs.ErrNotExist)
		require.Empty(t, found)
		program := writeDiscoveryCLI(t, good, "codex", "exit 91\n")
		t.Setenv("PATH", empty+":"+nonexecutable+":"+good)
		found, err = codex.Discover(t.Context(), agent.DiscoverOptions{PathOnly: true})
		require.NoError(t, err)
		require.Equal(t, agent.Installation{Executable: program}, found)
	})

	t.Run("symlink preserves entry", func(t *testing.T) {
		base, bin := t.TempDir(), t.TempDir()
		writeDiscoveryCLI(t, base, "binary", "echo 'codex-cli 0.179.0'\n")
		require.NoError(t, os.Symlink("../"+filepath.Base(base)+"/binary", filepath.Join(bin, "codex")))
		t.Setenv("PATH", bin)
		found, err := codex.Discover(t.Context(), agent.DiscoverOptions{})
		require.NoError(t, err)
		require.Equal(t, agent.Installation{Executable: filepath.Join(bin, "codex"), Version: "0.179.0"}, found)
	})

	for _, name := range []string{"relative", "dot", "absolute project", "linked project", "broken link", "writable entry", "writable directory", "inaccessible directory", "writable target parent"} {
		t.Run(name, func(t *testing.T) {
			bin, later, work := t.TempDir(), t.TempDir(), t.TempDir()
			marker := filepath.Join(work, "started")
			script := fmt.Sprintf("touch %q\necho 'codex-cli 0.179.0'\n", marker)
			writeDiscoveryCLI(t, later, "codex", script)
			t.Chdir(work)
			switch name {
			case "relative", "dot", "absolute project":
				dir := filepath.Join(work, "bin")
				if name == "dot" {
					dir = work
				} else {
					require.NoError(t, os.Mkdir(dir, 0o700))
				}
				writeDiscoveryCLI(t, dir, "codex", script)
				bin = dir
				if name == "relative" {
					bin = "bin"
				}
				if name == "dot" {
					bin = ""
				}
			case "broken link":
				require.NoError(t, os.Symlink("missing", filepath.Join(bin, "codex")))
			case "linked project":
				program := writeDiscoveryCLI(t, work, "binary", script)
				require.NoError(t, os.Symlink(program, filepath.Join(bin, "codex")))
			case "writable entry":
				require.NoError(t, os.Chmod(writeDiscoveryCLI(t, bin, "codex", script), 0o777))
			case "writable directory":
				writeDiscoveryCLI(t, bin, "codex", script)
				require.NoError(t, os.Chmod(bin, 0o777))
			case "inaccessible directory":
				if os.Geteuid() == 0 {
					t.Skip("root bypasses directory search permission")
				}
				writeDiscoveryCLI(t, bin, "codex", script)
				require.NoError(t, os.Chmod(bin, 0o600))
				defer func() { require.NoError(t, os.Chmod(bin, 0o700)) }()
			case "writable target parent":
				target := t.TempDir()
				program := writeDiscoveryCLI(t, target, "codex", script)
				require.NoError(t, os.Chmod(target, 0o777))
				require.NoError(t, os.Symlink(program, filepath.Join(bin, "codex")))
			}
			t.Setenv("PATH", bin+":"+later)
			found, err := codex.Discover(t.Context(), agent.DiscoverOptions{})
			requireDiscoveryFailure(t, found, err, agent.ErrorFailedPrecondition, "discovery_untrusted_path")
			require.NoFileExists(t, marker)
		})
	}
}

func TestDiscoverInvalidOrCanceledContext(t *testing.T) {
	bin := t.TempDir()
	marker := filepath.Join(bin, "started")
	writeDiscoveryCLI(t, bin, "codex", fmt.Sprintf("touch %q\necho 'codex-cli 0.179.0'\n", marker))
	t.Setenv("PATH", bin)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	found, err := codex.Discover(ctx, agent.DiscoverOptions{})
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, found)
	require.NoFileExists(t, marker)
}

func TestDiscoverProbeEnvironment(t *testing.T) {
	bin, nodeDir, home := t.TempDir(), t.TempDir(), t.TempDir()
	observed := filepath.Join(bin, "probe")
	writeDiscoveryCLI(t, nodeDir, "node", "test ${0##*/} = node\necho 1.10.0\n")
	writeDiscoveryCLI(t, bin, "pi", fmt.Sprintf(`test -z "${AGENT_DISCOVERY_SECRET-}"
test -z "${NODE_OPTIONS-}"
test -z "${XDG_CONFIG_HOME-}"
test -z "${BASH_ENV-}"
test -d "$HOME"
test "$HOME" != %q
test -z "$(ls -A "$HOME")"
test -z "$(ls -A .)"
test "$PWD" != "$HOME"
test -z "$(cat)"
test "${PATH#*:}" = "/usr/bin:/bin"
printf '%%s\n' "$TMPDIR" > %q
echo 'synthetic stderr' >&2
exec /usr/bin/env node --version
`, home, observed))
	t.Setenv("PATH", bin+":"+nodeDir)
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", "/not/an/allowed/tempdir")
	for _, key := range []string{"AGENT_DISCOVERY_SECRET", "NODE_OPTIONS", "XDG_CONFIG_HOME", "BASH_ENV"} {
		t.Setenv(key, "synthetic-secret")
	}
	found, err := pi.Discover(t.Context(), agent.DiscoverOptions{})
	require.NoError(t, err)
	require.Equal(t, "1.10.0", found.Version)
	data, err := os.ReadFile(observed)
	require.NoError(t, err)
	_, err = os.Stat(strings.TrimSpace(string(data)))
	require.ErrorIs(t, err, fs.ErrNotExist)
}

func TestDiscoverNodeShebang(t *testing.T) {
	bin, nodeDir := t.TempDir(), t.TempDir()
	program := filepath.Join(bin, "pi")
	marker := filepath.Join(bin, "started")
	require.NoError(t, os.WriteFile(program, []byte("#!/usr/bin/env node\n"), 0o700))
	node := fmt.Sprintf("#!/bin/sh\nset -eu\ntest \"$#\" -eq 2\ntest \"$1\" = %q\ntest \"$2\" = --version\ntouch %q\necho 1.10.0\n", program, marker)
	require.NoError(t, os.WriteFile(filepath.Join(nodeDir, "node"), []byte(node), 0o700))
	t.Setenv("PATH", bin+":"+nodeDir)
	found, err := pi.Discover(t.Context(), agent.DiscoverOptions{PathOnly: true})
	require.NoError(t, err)
	require.Equal(t, agent.Installation{Executable: program}, found)
	require.NoFileExists(t, marker)
	found, err = pi.Discover(t.Context(), agent.DiscoverOptions{})
	require.NoError(t, err)
	require.FileExists(t, marker)
	require.Equal(t, agent.Installation{Executable: program, Version: "1.10.0"}, found)
}

func TestDiscoverSystemEnvAliases(t *testing.T) {
	const systemEnv = "/usr/bin/env"
	for _, name := range []string{"canonical", "symlink", "case alias"} {
		t.Run(name, func(t *testing.T) {
			bin := t.TempDir()
			interpreter := systemEnv
			switch name {
			case "symlink":
				interpreter = filepath.Join(bin, "launcher")
				require.NoError(t, os.Symlink(systemEnv, interpreter))
			case "case alias":
				interpreter = "/usr/bin/ENV"
				original, err := os.Stat(systemEnv)
				require.NoError(t, err)
				alias, err := os.Stat(interpreter)
				if os.IsNotExist(err) {
					t.Skip("system env has no case alias on this filesystem")
				}
				require.NoError(t, err)
				if !os.SameFile(alias, original) {
					t.Skip("case alias is not the same system env file")
				}
			}
			untrusted := filepath.Join(t.TempDir(), "writable")
			require.NoError(t, os.Mkdir(untrusted, 0o700))
			require.NoError(t, os.Chmod(untrusted, 0o777))
			unsafeShell := filepath.Join(untrusted, "sh")
			require.NoError(t, os.Symlink("/bin/sh", unsafeShell))
			t.Setenv("PATH", bin)

			for _, pathOnly := range []bool{true, false} {
				t.Run(fmt.Sprintf("pathOnly=%t", pathOnly), func(t *testing.T) {
					program := filepath.Join(bin, "codex")
					marker := filepath.Join(t.TempDir(), "started")
					body := fmt.Sprintf("echo called >> %q\necho 'codex-cli 0.179.0'\n", marker)
					opts := agent.DiscoverOptions{PathOnly: pathOnly}
					require.NoError(t, os.WriteFile(program, []byte("#!"+interpreter+" "+unsafeShell+"\n"+body), 0o700))
					found, err := codex.Discover(t.Context(), opts)
					assert.NoFileExists(t, marker)
					requireDiscoveryFailure(t, found, err, agent.ErrorFailedPrecondition, "discovery_untrusted_path")

					positiveInterpreter := interpreter
					if name == "symlink" && !pathOnly {
						positiveInterpreter = filepath.Join(t.TempDir(), "env")
						require.NoError(t, os.Symlink(systemEnv, positiveInterpreter))
					}
					require.NoError(t, os.WriteFile(program, []byte("#!"+positiveInterpreter+" sh\n"+body), 0o700))
					found, err = codex.Discover(t.Context(), opts)
					require.NoError(t, err)
					if pathOnly {
						require.NoFileExists(t, marker)
						require.Equal(t, agent.Installation{Executable: program}, found)
					} else {
						calls, err := os.ReadFile(marker)
						require.NoError(t, err)
						require.Equal(t, "called\n", string(calls))
						require.Equal(t, agent.Installation{Executable: program, Version: "0.179.0"}, found)
					}
				})
			}
		})
	}
}

func TestDiscoverProbeFailures(t *testing.T) {
	for _, test := range []struct {
		name, script, reason string
		code                 agent.ErrorCode
	}{
		{"invalid", "echo synthetic-secret\n", "discovery_invalid_version", agent.ErrorUnavailable},
		{"multiline", "echo synthetic-secret; echo 'codex-cli 0.179.0'\n", "discovery_invalid_version", agent.ErrorUnavailable},
		{"nonzero", "echo 'codex-cli 0.179.0'; echo synthetic-secret >&2; exit 4\n", "discovery_probe_failed", agent.ErrorUnavailable},
		{"overflow", "printf '%4097s' synthetic-secret; sleep 10\n", "discovery_output_limit", agent.ErrorResourceExhausted},
		{"prerelease", "echo 'codex-cli 0.179.0-rc.1'\n", "discovery_unsupported_version", agent.ErrorUnsupported},
	} {
		t.Run(test.name, func(t *testing.T) {
			bin := t.TempDir()
			writeDiscoveryCLI(t, bin, "codex", test.script)
			t.Setenv("PATH", bin)
			found, err := codex.Discover(t.Context(), agent.DiscoverOptions{})
			requireDiscoveryFailure(t, found, err, test.code, test.reason)
			assert.NotContains(t, err.Error(), bin)
			assert.NotContains(t, err.Error(), "synthetic-secret")
		})
	}

	t.Run("replacement during probe", func(t *testing.T) {
		bin := t.TempDir()
		writeDiscoveryCLI(t, bin, "replacement", "echo 'codex-cli 9.2.3'\n")
		writeDiscoveryCLI(t, bin, "codex", "mv \"${0%/*}/replacement\" \"$0\"; echo 'codex-cli 0.179.0'\n")
		t.Setenv("PATH", bin)
		found, err := codex.Discover(t.Context(), agent.DiscoverOptions{})
		requireDiscoveryFailure(t, found, err, agent.ErrorFailedPrecondition, "discovery_untrusted_path")
	})
}

func TestDiscoverProbeCleanup(t *testing.T) {
	for _, name := range []string{"success", "caller deadline", "canceled", "default deadline", "inherited stdout"} {
		t.Run(name, func(t *testing.T) {
			bin := t.TempDir()
			ready, escaped := filepath.Join(bin, "ready"), filepath.Join(bin, "escaped")
			wait := 650 * time.Millisecond
			linger := "0.6"
			switch name {
			case "caller deadline":
				wait, linger = 1650*time.Millisecond, "1.6"
			case "default deadline":
				wait, linger = 3050*time.Millisecond, "3"
			}
			background := fmt.Sprintf("(sleep %s; touch %q) >/dev/null 2>&1 &\ntouch %q\n", linger, escaped, ready)
			body := "sleep 10\n"
			switch name {
			case "success":
				body = "echo 'codex-cli 0.179.0'\n"
			case "inherited stdout":
				background = strings.Replace(background, " >/dev/null 2>&1", "", 1)
				body = "echo 'codex-cli 0.179.0'\n"
			}
			writeDiscoveryCLI(t, bin, "codex", background+body)
			t.Setenv("PATH", bin)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if name == "caller deadline" {
				var stop context.CancelFunc
				ctx, stop = context.WithTimeout(ctx, time.Second)
				defer stop()
			}
			if name == "canceled" {
				probing := make(chan error, 1)
				go func() {
					_, err := codex.Discover(ctx, agent.DiscoverOptions{})
					probing <- err
				}()
				require.Eventually(t, func() bool {
					_, err := os.Stat(ready)
					return err == nil
				}, 1500*time.Millisecond, 5*time.Millisecond)
				cancel()
				require.ErrorIs(t, <-probing, context.Canceled)
			} else {
				found, err := codex.Discover(ctx, agent.DiscoverOptions{})
				switch name {
				case "success":
					require.NoError(t, err)
					require.Equal(t, "0.179.0", found.Version)
				case "inherited stdout":
					requireDiscoveryFailure(t, found, err, agent.ErrorUnavailable, "discovery_probe_failed")
				default:
					require.ErrorIs(t, err, context.DeadlineExceeded)
					require.Empty(t, found)
				}
				require.FileExists(t, ready)
			}
			readyInfo, err := os.Stat(ready)
			require.NoError(t, err)
			time.Sleep(time.Until(readyInfo.ModTime().Add(wait)))
			require.NoFileExists(t, escaped)
		})
	}
}

func TestDiscoverProbeScratch(t *testing.T) {
	t.Run("does not follow links", func(t *testing.T) {
		bin, external := t.TempDir(), t.TempDir()
		marker := filepath.Join(external, "keep")
		require.NoError(t, os.WriteFile(marker, nil, 0o600))
		writeDiscoveryCLI(t, bin, "codex", fmt.Sprintf("ln -s %q \"$HOME/link\"\necho 'codex-cli 0.179.0'\n", external))
		t.Setenv("PATH", bin)
		found, err := codex.Discover(t.Context(), agent.DiscoverOptions{})
		require.NoError(t, err)
		require.Equal(t, "0.179.0", found.Version)
		require.FileExists(t, marker)
	})

	t.Run("redacts cleanup errors", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root can remove directories without search permission")
		}
		bin := t.TempDir()
		record := filepath.Join(bin, "scratch")
		writeDiscoveryCLI(t, bin, "codex", fmt.Sprintf(`printf '%%s\n' "$TMPDIR" > %q
mkdir "$HOME/synthetic-secret"
touch "$HOME/synthetic-secret/item"
chmod 000 "$HOME/synthetic-secret"
echo 'codex-cli 0.179.0'
`, record))
		t.Setenv("PATH", bin)
		found, err := codex.Discover(t.Context(), agent.DiscoverOptions{})
		data, readErr := os.ReadFile(record)
		require.NoError(t, readErr)
		scratch := strings.TrimSpace(string(data))
		require.Equal(t, "/tmp", filepath.Dir(scratch))
		require.True(t, strings.HasPrefix(filepath.Base(scratch), "agent-sdk-discover-"))
		locked := filepath.Join(scratch, "home", "synthetic-secret")
		for _, dir := range []string{scratch, filepath.Dir(locked), locked} {
			info, statErr := os.Lstat(dir)
			require.NoError(t, statErr)
			require.True(t, info.IsDir())
		}
		t.Cleanup(func() {
			require.NoError(t, os.Chmod(locked, 0o700))
			require.NoError(t, os.RemoveAll(scratch))
		})
		requireDiscoveryFailure(t, found, err, agent.ErrorUnavailable, "discovery_probe_cleanup")
		assert.NotContains(t, err.Error(), scratch)
		assert.NotContains(t, err.Error(), "synthetic-secret")
	})
}

func writeDiscoveryCLI(t *testing.T, dir, name, script string) string {
	t.Helper()
	program := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(program, []byte("#!/bin/sh\nset -eu\ntest \"$#\" -eq 1\ntest \"$1\" = --version\n"+script), 0o700))
	return program
}

func requireDiscoveryFailure(t *testing.T, found agent.Installation, err error, code agent.ErrorCode, reason string) {
	t.Helper()
	require.Empty(t, found)
	var classified *agent.Error
	require.ErrorAs(t, err, &classified)
	require.Equal(t, code, classified.Code)
	require.Equal(t, reason, classified.Reason)
}
