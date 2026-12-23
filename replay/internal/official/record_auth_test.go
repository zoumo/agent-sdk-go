package official

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

func TestOfficialRecordPreparesAntigravityLoginBeforeStartingDriver(t *testing.T) {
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
case "$1" in
  --version) printf 'fixture-agy 1.0\n'; exit 0 ;;
  login) [ ! -L "$HOME/Library/Keychains/login.keychain-db" ] || exit 9; exit 0 ;;
  *) exit 9 ;;
esac
`), 0o700))
	observed := filepath.Join(t.TempDir(), "driver-observation")
	driver := filepath.Join(bin, "agent-sdk-testify-antigravity")
	driverScript := fmt.Sprintf(`#!/bin/sh
if ls %q/packages/*/executions/*/capture/authentication.json >/dev/null 2>&1; then
  printf prepared > %q
else
  printf missing > %q
fi
exit 0
`, fixtureDir, observed, observed)
	require.NoError(t, os.WriteFile(driver, []byte(driverScript), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	err = Record(lifecycle.WithOfflineKeychain(t.Context(), ""), RecordOptions{
		FixtureDir: fixtureDir,
		Command:    cli,
		Timeout:    10 * time.Second,
	})
	require.Error(t, err, "the synthetic driver intentionally produced no protocol evidence")
	data, readErr := os.ReadFile(observed)
	require.NoError(t, readErr)
	require.Equal(t, "prepared", string(data))
}
