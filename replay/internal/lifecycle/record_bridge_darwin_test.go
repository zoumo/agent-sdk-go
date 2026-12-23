package lifecycle_test

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
	"github.com/zoumo/agent-sdk-go/replay/internal/protocol/capture"
	"github.com/zoumo/agent-sdk-go/replay/internal/record"
)

func TestOfficialRecordRevalidatesCredentialBridgeBeforePeerLaunch(t *testing.T) {
	const keychain = "Library/Keychains/login.keychain-db"
	account, err := user.Current()
	if err != nil || !filepath.IsAbs(account.HomeDir) {
		t.Skip("test requires a local macOS account home")
	}
	source := filepath.Join(account.HomeDir, keychain)
	sourceInfo, err := os.Lstat(source)
	if err != nil || !sourceInfo.Mode().IsRegular() {
		t.Skip("test requires a local macOS login keychain file")
	}
	for _, scenario := range []string{"missing-before-version", "missing-before-status", "replaced-before-status", "removed-by-status"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			fixtureDir := filepath.Join(root, "fixture")
			_, err := lifecycle.Prepare(lifecycle.PrepareOptions{
				FixtureDir: fixtureDir,
				Agent:      "antigravity",
				Case:       "session.resume-with-context",
				Model:      "gemini-helium",
				AuthMode:   corpus.AntigravityAuthOfficialLogin,
			})
			require.NoError(t, err)
			command := filepath.Join(root, "synthetic-agy")
			marker := filepath.Join(root, "native-start")
			removeOnStatus := filepath.Join(root, "remove-on-status")
			script := fmt.Sprintf(`#!/bin/sh
case "$1 $2" in
  "--version ") printf 'version\n' >> %q; printf 'synthetic-agy 1.0\n' ;;
  "login --status")
    printf 'status\n' >> %q
    if [ -f %q ]; then /bin/rm "$HOME/%s" || exit 2; fi
    ;;
  *) printf 'capture\n' >> %q; exit 2 ;;
esac
`, marker, marker, removeOnStatus, keychain, marker)
			require.NoError(t, os.WriteFile(command, []byte(script), 0o700))

			official, err := lifecycle.BeginOfficial(fixtureDir, "record")
			require.NoError(t, err)
			plan, err := lifecycle.LoadPlan(official.Fixture)
			require.NoError(t, err)
			ids := lifecycle.ConnectionIDs(official.Fixture.Source, plan)
			launchEnv, err := official.AuthorizeRecord(tool.DigestBytes([]byte("synthetic driver")), ids)
			require.NoError(t, err)
			origin, err := official.RecordOrigin()
			require.NoError(t, err)
			prepared := record.Prepared{
				FixtureDir: fixtureDir,
				Connection: "main",
				Args:       []string{"--fixture-dir", fixtureDir, "--cmd", command, "--"},
				Command:    command,
				Target:     "local",
				Timeout:    5 * time.Second,
			}
			require.NoError(t, record.PrepareOfficial(t.Context(), prepared, origin))
			firstLaunches, err := os.ReadFile(marker)
			require.NoError(t, err)
			require.Equal(t, []string{"version", "status", "status"}, strings.Fields(string(firstLaunches)))
			require.NoError(t, os.Remove(marker))

			overlayHome, err := os.Readlink(filepath.Join(lifecycle.RouteRoot(official.FixtureDir, "record"), "home"))
			require.NoError(t, err)
			bridge := filepath.Join(overlayHome, keychain)
			linked, err := os.Readlink(bridge)
			require.NoError(t, err)
			if linked != source {
				t.Fatal("bridge does not point to the account login keychain")
			}
			preparedPlan := filepath.Join(filepath.Dir(overlayHome), "record-plan.json")
			require.FileExists(t, preparedPlan)

			receipts, err := filepath.Glob(filepath.Join(official.FixtureDir, "packages", "*", "executions", "*", "isolation.json"))
			require.NoError(t, err)
			require.Len(t, receipts, 1)
			var isolation tool.Object
			require.NoError(t, tool.ReadJSON(receipts[0], &isolation))
			require.Equal(t, tool.Object{"kind": "macos-login-keychain", "platform": "darwin", "validated": true}, tool.Obj(isolation["credentialBridge"]))

			connection := "probe"
			switch scenario {
			case "missing-before-version":
				require.NoError(t, os.Remove(bridge))
				require.NoError(t, os.Remove(preparedPlan))
			case "missing-before-status":
				require.NoError(t, os.Remove(bridge))
			case "replaced-before-status":
				require.NoError(t, os.Remove(bridge))
				require.NoError(t, os.Symlink(filepath.Join(root, "unrelated"), bridge))
			case "removed-by-status":
				connection = "main"
				require.NoError(t, os.WriteFile(removeOnStatus, nil, 0o600))
			}
			require.Contains(t, ids, connection)
			for name, value := range launchEnv {
				t.Setenv(name, value)
			}
			require.NoError(t, tool.WriteJSON(filepath.Join(official.Dir, "peer-"+connection+".process.json"), tool.Object{"supervisorPid": os.Getppid()}))
			prepared.Connection = connection
			stream, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
			require.NoError(t, err)
			t.Cleanup(func() { _ = stream.Close() })
			_, err = record.Run(t.Context(), prepared, capture.IO{In: stream, Out: stream, Err: stream})
			require.ErrorContains(t, err, "macOS login keychain bridge")
			if scenario == "removed-by-status" {
				launches, err := os.ReadFile(marker)
				require.NoError(t, err)
				require.Equal(t, "status\n", string(launches))
			} else {
				require.NoFileExists(t, marker)
			}
			after, err := os.Lstat(source)
			require.True(t, err == nil && os.SameFile(sourceInfo, after), "account login keychain changed identity")
		})
	}
}
