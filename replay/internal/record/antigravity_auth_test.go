package record

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/antigravityconfig"
	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
	"github.com/zoumo/agent-sdk-go/replay/internal/native"
)

type fixtureTerminal struct {
	mu     sync.Mutex
	output bytes.Buffer
}

func (*fixtureTerminal) Read([]byte) (int, error) { return 0, io.EOF }

func (t *fixtureTerminal) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.output.Write(p)
}

func (t *fixtureTerminal) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.output.String()
}

func (*fixtureTerminal) Close() error { return nil }

func TestFixtureTerminalSeparatesInputFromOutput(t *testing.T) {
	for _, testCase := range []struct {
		name string
		run  func(*testing.T, *fixtureTerminal)
	}{
		{
			name: "read before write",
			run: func(t *testing.T, terminal *fixtureTerminal) {
				input, err := io.ReadAll(terminal)
				require.NoError(t, err)
				require.Empty(t, input)
				_, err = terminal.Write([]byte("fixture output"))
				require.NoError(t, err)
			},
		},
		{
			name: "write before read",
			run: func(t *testing.T, terminal *fixtureTerminal) {
				_, err := terminal.Write([]byte("fixture output"))
				require.NoError(t, err)
				input, err := io.ReadAll(terminal)
				require.NoError(t, err)
				require.Empty(t, input)
			},
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			terminal := &fixtureTerminal{}
			testCase.run(t, terminal)
			require.Equal(t, "fixture output", terminal.String())
		})
	}
}

type officialLoginFailurePolicy struct {
	cli         string
	overlayRoot string
}

func fixtureCredentialBridgeReady() error { return nil }

func (p *officialLoginFailurePolicy) Prepare(ctx context.Context, run lifecycle.RecordContext, track lifecycle.RecordProbeTracker) (tool.Object, error) {
	p.overlayRoot = run.OverlayRoot()
	plan := run.Plan()
	execution := run.Execution()
	execution.RuntimeEnv = antigravityconfig.WithoutGeminiAuthentication(execution.RuntimeEnv)
	options := native.Options{CLI: p.cli, RuntimeEnv: execution.RuntimeEnv, ProbeProcess: track}
	if err := native.PrepareNative(ctx, &options, plan, run.OverlayRoot()); err != nil {
		return nil, err
	}
	return plan, prepareAntigravityAuthentication(ctx, plan, execution, run.ArtifactRoot(), run.Connection(), true,
		func() (io.ReadWriteCloser, error) { return &fixtureTerminal{}, nil }, run.ValidateCredentialBridge)
}

func (*officialLoginFailurePolicy) Capture(context.Context, lifecycle.RecordContext) error {
	return errors.New("unexpected capture after login failure")
}

func (*officialLoginFailurePolicy) Package(context.Context, lifecycle.RecordContext) (*corpus.Material, error) {
	return nil, errors.New("unexpected packaging after login failure")
}

func antigravityAuthFixture(t *testing.T) (tool.Object, lifecycle.Execution, string) {
	t.Helper()
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	workspace := filepath.Join(root, "workspace")
	home := filepath.Join(root, "home")
	capture := filepath.Join(root, "capture")
	require.NoError(t, os.MkdirAll(workspace, 0o700))
	require.NoError(t, os.MkdirAll(home, 0o700))
	require.NoError(t, os.MkdirAll(capture, 0o700))
	cli := filepath.Join(root, "fixture-antigravity")
	script := `#!/bin/sh
case "$1 $2" in
  "login --status")
    [ "${TEST_STATUS_BROKEN:-}" != 1 ] || exit 2
    [ -f "$HOME/authenticated" ] && exit 0
    exit 1
    ;;
  "acp --login")
    [ "$#" -eq 3 ] && [ "$3" = "--disable-telemetry" ] || exit 20
    [ -z "${GEMINI_API_KEY+x}" ] || exit 21
    [ -z "${GOOGLE_GEMINI_BASE_URL+x}" ] || exit 22
    [ "$HOME" = "$TEST_EXPECTED_HOME" ] || exit 23
    [ "$XDG_CONFIG_HOME" = "$TEST_EXPECTED_HOME/.config" ] || exit 24
    [ "$(pwd -P)" = "$TEST_EXPECTED_WORKSPACE" ] || exit 25
    if [ -n "${TEST_LOGIN_PGID_FILE:-}" ]; then
      /bin/ps -o pgid= -p "$$" > "$TEST_LOGIN_PGID_FILE" || exit 28
    fi
    printf 'fixture interactive output\n' >&2
    case "${TEST_LOGIN_MODE:-success}" in
      success) : > "$HOME/authenticated" ;;
      success-without-confirmation) ;;
      fail) exit 5 ;;
      *) exit 27 ;;
    esac
    exit 0
    ;;
esac
exit 26
`
	require.NoError(t, os.WriteFile(cli, []byte(script), 0o700))
	digest, err := tool.FileDigest(cli)
	require.NoError(t, err)
	plan := tool.Object{
		"provider":      "antigravity",
		"caseId":        "SDK-CASE-044",
		"driverProfile": "ordinary-resume",
		"model":         "gemini-helium",
		"authMode":      corpus.AntigravityAuthOfficialLogin,
		"cli":           cli,
		"cliSHA256":     digest,
	}
	execution := lifecycle.Execution{
		Home:      home,
		Workspace: workspace,
		RuntimeEnv: map[string]string{
			"PATH":                    os.Getenv("PATH"),
			"HOME":                    home,
			"TMPDIR":                  filepath.Join(root, "tmp"),
			"XDG_CONFIG_HOME":         filepath.Join(home, ".config"),
			"GOOGLE_GEMINI_BASE_URL":  "http://fixture.invalid",
			"TEST_LOGIN_MODE":         "success",
			"TEST_EXPECTED_HOME":      home,
			"TEST_EXPECTED_WORKSPACE": workspace,
		},
	}
	execution.RuntimeEnv["GEMINI_"+"API_KEY"] = "synthetic-routing-value"
	return plan, execution, root
}

func TestAntigravityOfficialLoginUsesExistingAuthentication(t *testing.T) {
	plan, execution, root := antigravityAuthFixture(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, "home", "authenticated"), nil, 0o600))
	calls := 0
	err := prepareAntigravityAuthentication(context.Background(), plan, execution, filepath.Join(root, "capture"), "main", true, func() (io.ReadWriteCloser, error) {
		calls++
		return nil, errors.New("login must not open")
	}, fixtureCredentialBridgeReady)
	require.NoError(t, err)
	require.Zero(t, calls)
	receipt, err := os.ReadFile(filepath.Join(root, "capture", corpus.AntigravityAuthenticationFile))
	require.NoError(t, err)
	require.NoFileExists(t, filepath.Join(root, corpus.AntigravityAuthenticationFile))
	require.Contains(t, string(receipt), `"loginInvoked": false`)
	require.NotContains(t, string(receipt), "loginProcess")
}

func TestAntigravityOfficialLoginPeerVerifiesCurrentStatusWithoutLoggingIn(t *testing.T) {
	plan, execution, root := antigravityAuthFixture(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, "home", "authenticated"), nil, 0o600))
	capture := filepath.Join(root, "capture")
	require.NoError(t, prepareAntigravityAuthentication(context.Background(), plan, execution, capture, "main", true, nil, fixtureCredentialBridgeReady))
	execution.RuntimeEnv["TEST_STATUS_BROKEN"] = "1"
	err := prepareAntigravityAuthentication(context.Background(), plan, execution, capture, "probe", false, nil, fixtureCredentialBridgeReady)
	require.ErrorContains(t, err, "unsupported exit code")
}

func TestAntigravityOfficialLoginRunsNativeLoginOutsideCapture(t *testing.T) {
	plan, execution, root := antigravityAuthFixture(t)
	terminal := &fixtureTerminal{}
	calls := 0
	err := prepareAntigravityAuthentication(context.Background(), plan, execution, filepath.Join(root, "capture"), "main", true, func() (io.ReadWriteCloser, error) {
		calls++
		return terminal, nil
	}, fixtureCredentialBridgeReady)
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	require.Contains(t, terminal.String(), "fixture interactive output")
	require.NoError(t, corpus.ValidateAntigravityAuthentication(filepath.Join(root, "capture"), plan))
	receipt, err := os.ReadFile(filepath.Join(root, "capture", corpus.AntigravityAuthenticationFile))
	require.NoError(t, err)
	require.NotContains(t, string(receipt), "fixture interactive output")
	require.NotContains(t, string(receipt), "synthetic-routing-value")
	require.NotContains(t, string(receipt), "fixture.invalid")
	require.Equal(t, []string{"acp", "--login", "--disable-telemetry"}, corpus.AntigravityLoginArgs())
}

func TestAntigravityOfficialLoginKeepsTheCallersForegroundProcessGroup(t *testing.T) {
	plan, execution, root := antigravityAuthFixture(t)
	pgidPath := filepath.Join(root, "login.pgid")
	execution.RuntimeEnv["TEST_LOGIN_PGID_FILE"] = pgidPath
	err := prepareAntigravityAuthentication(context.Background(), plan, execution, filepath.Join(root, "capture"), "main", true, func() (io.ReadWriteCloser, error) {
		return &fixtureTerminal{}, nil
	}, fixtureCredentialBridgeReady)
	require.NoError(t, err)
	data, err := os.ReadFile(pgidPath)
	require.NoError(t, err)
	pgid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	require.NoError(t, err)
	require.Equal(t, syscall.Getpgrp(), pgid)
}

func TestAntigravityOfficialLoginRequiresTerminalProgressAndReuse(t *testing.T) {
	for _, testCase := range []struct {
		name   string
		mutate func(*testing.T, map[string]string)
		open   antigravityTerminalOpener
		err    string
	}{
		{
			name: "terminal unavailable",
			open: func() (io.ReadWriteCloser, error) { return nil, errors.New("fixture terminal unavailable") },
			err:  "terminal is unavailable",
		},
		{
			name:   "login fails",
			mutate: func(_ *testing.T, env map[string]string) { env["TEST_LOGIN_MODE"] = "fail" },
			err:    "did not exit successfully",
		},
		{
			name: "status remains unauthenticated",
			mutate: func(_ *testing.T, env map[string]string) {
				env["TEST_LOGIN_MODE"] = "success-without-confirmation"
			},
			err: "did not become available",
		},
		{
			name: "status process fails",
			mutate: func(_ *testing.T, env map[string]string) {
				env["TEST_STATUS_BROKEN"] = "1"
			},
			err: "unsupported exit code",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			plan, execution, root := antigravityAuthFixture(t)
			if testCase.mutate != nil {
				testCase.mutate(t, execution.RuntimeEnv)
			}
			opener := testCase.open
			if opener == nil {
				opener = func() (io.ReadWriteCloser, error) { return &fixtureTerminal{}, nil }
			}
			err := prepareAntigravityAuthentication(context.Background(), plan, execution, filepath.Join(root, "capture"), "main", true, opener, fixtureCredentialBridgeReady)
			require.ErrorContains(t, err, testCase.err)
			_, statErr := os.Stat(filepath.Join(root, "capture", corpus.AntigravityAuthenticationFile))
			require.ErrorIs(t, statErr, os.ErrNotExist)
		})
	}
}

func TestAntigravityOfficialLoginRequiresPreparedReceiptForEveryPeer(t *testing.T) {
	for _, connection := range []string{"main", "probe"} {
		t.Run(connection, func(t *testing.T) {
			plan, execution, root := antigravityAuthFixture(t)
			err := prepareAntigravityAuthentication(context.Background(), plan, execution, filepath.Join(root, "capture"), connection, false, nil, fixtureCredentialBridgeReady)
			require.ErrorContains(t, err, "requires its prepared main authentication receipt")
			_, statErr := os.Stat(filepath.Join(root, "capture", corpus.AntigravityAuthenticationFile))
			require.ErrorIs(t, statErr, os.ErrNotExist)
		})
	}
}

func TestAntigravityOfficialLoginEnvironmentPreservesIsolationWithoutModelRouting(t *testing.T) {
	original := map[string]string{
		"HOME":                   "/isolated/home",
		"GOOGLE_GEMINI_BASE_URL": "http://fixture.invalid",
	}
	original["GEMINI_"+"API_KEY"] = "synthetic-routing-value"
	filtered := antigravityconfig.WithoutGeminiAuthentication(original)
	require.Equal(t, "/isolated/home", filtered["HOME"])
	require.NotContains(t, filtered, "GEMINI_API_KEY")
	require.NotContains(t, filtered, "GOOGLE_GEMINI_BASE_URL")
	require.Contains(t, original, "GEMINI_API_KEY")
}

func TestOfficialLoginFailureCleansScratchAndAllowsSameFixtureRetry(t *testing.T) {
	ctx := lifecycle.WithOfflineKeychain(t.Context(), "")
	fixtureDir := filepath.Join(t.TempDir(), "fixture")
	_, err := lifecycle.Prepare(lifecycle.PrepareOptions{
		FixtureDir: fixtureDir,
		Agent:      "antigravity",
		Case:       "session.resume-with-context",
		Model:      "gemini-helium",
		AuthMode:   corpus.AntigravityAuthOfficialLogin,
	})
	require.NoError(t, err)

	bin := t.TempDir()
	cli := filepath.Join(bin, "fixture-agy")
	require.NoError(t, os.WriteFile(cli, []byte(`#!/bin/sh
if [ "$#" -eq 1 ] && [ "$1" = "--version" ]; then
  printf 'fixture-agy 1.0\n'
  exit 0
fi
if [ "$#" -eq 2 ] && [ "$1" = "login" ] && [ "$2" = "--status" ]; then
  exit 1
fi
if [ "$#" -eq 3 ] && [ "$1" = "acp" ] && [ "$2" = "--login" ] && [ "$3" = "--disable-telemetry" ]; then
  mkdir -p "$HOME/.gemini/antigravity-cli" "$TMPDIR"
  printf 'synthetic failed login\n' > "$HOME/.gemini/antigravity-cli/failed-login"
  printf 'synthetic failed login\n' > "$TMPDIR/failed-login"
  exit 5
fi
exit 26
`), 0o700))

	for range 2 {
		official, err := lifecycle.BeginOfficialWithContext(ctx, fixtureDir, "record")
		require.NoError(t, err)
		plan, err := lifecycle.LoadPlan(official.Fixture)
		require.NoError(t, err)
		_, err = official.AuthorizeRecord(tool.DigestBytes([]byte("synthetic driver")), lifecycle.ConnectionIDs(official.Fixture.Source, plan))
		require.NoError(t, err)
		require.NoError(t, official.TrackProcess("driver", "not-started", 0))
		origin, err := official.RecordOrigin()
		require.NoError(t, err)
		policy := &officialLoginFailurePolicy{cli: cli}
		err = lifecycle.PrepareRecord(ctx, lifecycle.RecordRequest{
			FixtureDir: fixtureDir,
			Connection: "main",
			Args:       []string{"--fixture-dir", fixtureDir, "--cmd", cli, "--"},
			Target:     "synthetic-target",
		}, policy, origin)
		require.ErrorContains(t, err, "did not exit successfully")

		marker := filepath.Join(policy.overlayRoot, "home", ".gemini", "antigravity-cli", "failed-login")
		tmpMarker := filepath.Join(policy.overlayRoot, "tmp", "failed-login")
		require.FileExists(t, marker)
		require.FileExists(t, tmpMarker)
		require.NoFileExists(t, filepath.Join(policy.overlayRoot, "capture", corpus.AntigravityAuthenticationFile))

		require.NoError(t, official.Complete(tool.Object{
			"schemaVersion": 3, "id": official.ID, "fixtureId": official.Fixture.FixtureID,
			"mode": "record", "status": "failed", "cleanupComplete": true,
		}))
		require.NoFileExists(t, marker)
		require.NoFileExists(t, tmpMarker)
		require.DirExists(t, policy.overlayRoot)
	}
}
