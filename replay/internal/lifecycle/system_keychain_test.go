//go:build unix

package lifecycle

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
)

func linkTestSystemKeychainBridge(home, source string) error {
	return linkSystemKeychainBridge(filepath.Dir(home), home, source)
}

func validateTestSystemKeychainBridgeTarget(home, source string) error {
	return validateSystemKeychainBridgeTarget(filepath.Dir(home), home, source)
}

func removeTestSystemKeychainBridgeTarget(home, source string) error {
	return removeSystemKeychainBridgeTarget(filepath.Dir(home), home, source)
}

func openTestSystemKeychainHome(home string) (*unlinkedDirectory, bool, error) {
	return openUnlinkedSystemDirectory(filepath.Dir(home), home)
}

func TestSystemKeychainBridgeRequiredOnlyForOfficialAntigravityLogin(t *testing.T) {
	origin := &corpus.OfficialOrigin{}
	login := tool.Object{"authMode": corpus.AntigravityAuthOfficialLogin}
	require.True(t, systemKeychainBridgeRequired("antigravity", "record", login, origin))
	require.False(t, systemKeychainBridgeRequired("antigravity", "record", login, nil))
	require.False(t, systemKeychainBridgeRequired("antigravity", "mock", login, origin))
	require.False(t, systemKeychainBridgeRequired("codex", "record", login, origin))
	require.False(t, systemKeychainBridgeRequired("antigravity", "record", tool.Object{}, origin))
	require.False(t, systemKeychainBridgeRequired("antigravity", "record", tool.Object{"authMode": "other"}, origin))
}

func TestSystemKeychainBridgeLinksOnlyTheSingleKeychainFile(t *testing.T) {
	home := t.TempDir()
	source := filepath.Join(t.TempDir(), "login.keychain-db")
	require.NoError(t, os.WriteFile(source, []byte("synthetic-keychain"), 0o600))

	require.NoError(t, linkTestSystemKeychainBridge(home, source))
	require.NoError(t, linkTestSystemKeychainBridge(home, source))
	target := filepath.Join(home, "Library", "Keychains", "login.keychain-db")
	info, err := os.Lstat(target)
	require.NoError(t, err)
	require.NotZero(t, info.Mode()&os.ModeSymlink)
	linked, err := os.Readlink(target)
	require.NoError(t, err)
	require.Equal(t, source, linked)

	require.NoError(t, validateTestSystemKeychainBridgeTarget(home, source))
	require.Error(t, validateTestSystemKeychainBridgeTarget(home, filepath.Join(filepath.Dir(source), "other.keychain-db")))

	if !systemKeychainBridgeAtomicRestoreSupported() {
		require.ErrorContains(t, removeTestSystemKeychainBridgeTarget(home, source), "atomic non-replacing rename")
		require.FileExists(t, target)
		return
	}
	require.NoError(t, removeTestSystemKeychainBridgeTarget(home, source))
	require.NoFileExists(t, target)
	entries, err := os.ReadDir(filepath.Dir(target))
	require.NoError(t, err)
	require.Empty(t, entries)
	require.FileExists(t, source)
	contents, err := os.ReadFile(source)
	require.NoError(t, err)
	require.Equal(t, "synthetic-keychain", string(contents))
}

func TestSystemKeychainBridgeRejectsMissingSourceAndDestinationConflicts(t *testing.T) {
	t.Run("missing source", func(t *testing.T) {
		home := t.TempDir()
		missing := filepath.Join(t.TempDir(), "login.keychain-db")
		require.Error(t, linkTestSystemKeychainBridge(home, missing))
		require.NoDirExists(t, filepath.Join(home, "Library"))
	})

	t.Run("regular file", func(t *testing.T) {
		home := t.TempDir()
		source := filepath.Join(t.TempDir(), "login.keychain-db")
		require.NoError(t, os.WriteFile(source, []byte("source"), 0o600))
		target := filepath.Join(home, "Library", "Keychains", "login.keychain-db")
		require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o700))
		require.NoError(t, os.WriteFile(target, []byte("preserved"), 0o600))

		require.Error(t, linkTestSystemKeychainBridge(home, source))
		contents, err := os.ReadFile(target)
		require.NoError(t, err)
		require.Equal(t, "preserved", string(contents))
	})

	t.Run("other symlink", func(t *testing.T) {
		home := t.TempDir()
		root := t.TempDir()
		source := filepath.Join(root, "login.keychain-db")
		other := filepath.Join(root, "other.keychain-db")
		require.NoError(t, os.WriteFile(source, []byte("source"), 0o600))
		require.NoError(t, os.WriteFile(other, []byte("other"), 0o600))
		target := filepath.Join(home, "Library", "Keychains", "login.keychain-db")
		require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o700))
		require.NoError(t, os.Symlink(other, target))

		require.Error(t, linkTestSystemKeychainBridge(home, source))
		linked, err := os.Readlink(target)
		require.NoError(t, err)
		require.Equal(t, other, linked)
	})

	t.Run("parent symlink", func(t *testing.T) {
		home := t.TempDir()
		source := filepath.Join(t.TempDir(), "login.keychain-db")
		require.NoError(t, os.WriteFile(source, []byte("source"), 0o600))
		outside := filepath.Join(t.TempDir(), "outside")
		require.NoError(t, os.Mkdir(outside, 0o700))
		require.NoError(t, os.Symlink(outside, filepath.Join(home, "Library")))

		require.Error(t, linkTestSystemKeychainBridge(home, source))
		require.NoDirExists(t, filepath.Join(outside, "Keychains"))
	})
}

func TestSystemKeychainBridgeCleanupDoesNotFollowOrDeleteUnexpectedPaths(t *testing.T) {
	t.Run("regular destination", func(t *testing.T) {
		home := t.TempDir()
		source := filepath.Join(t.TempDir(), "login.keychain-db")
		require.NoError(t, os.WriteFile(source, []byte("source"), 0o600))
		target := filepath.Join(home, "Library", "Keychains", "login.keychain-db")
		require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o700))
		require.NoError(t, os.WriteFile(target, []byte("preserved"), 0o700))

		require.Error(t, removeTestSystemKeychainBridgeTarget(home, source))
		contents, err := os.ReadFile(target)
		require.NoError(t, err)
		require.Equal(t, "preserved", string(contents))
	})

	t.Run("wrong symlink target", func(t *testing.T) {
		home := t.TempDir()
		root := t.TempDir()
		source := filepath.Join(root, "login.keychain-db")
		other := filepath.Join(root, "other.keychain-db")
		require.NoError(t, os.WriteFile(source, []byte("source"), 0o600))
		require.NoError(t, os.WriteFile(other, []byte("preserved"), 0o600))
		target := filepath.Join(home, "Library", "Keychains", "login.keychain-db")
		require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o700))
		require.NoError(t, os.Symlink(other, target))

		require.Error(t, removeTestSystemKeychainBridgeTarget(home, source))
		linked, err := os.Readlink(target)
		require.NoError(t, err)
		require.Equal(t, other, linked)
		contents, err := os.ReadFile(other)
		require.NoError(t, err)
		require.Equal(t, "preserved", string(contents))
	})

	t.Run("parent symlink", func(t *testing.T) {
		home := t.TempDir()
		source := filepath.Join(t.TempDir(), "login.keychain-db")
		require.NoError(t, os.WriteFile(source, []byte("source"), 0o600))
		outside := t.TempDir()
		other := filepath.Join(outside, "other")
		require.NoError(t, os.WriteFile(other, []byte("preserved"), 0o600))
		require.NoError(t, os.Symlink(other, filepath.Join(outside, "login.keychain-db")))
		require.NoError(t, os.Symlink(outside, filepath.Join(home, "Library")))

		require.Error(t, removeTestSystemKeychainBridgeTarget(home, source))
		require.FileExists(t, other)
		require.FileExists(t, filepath.Join(outside, "login.keychain-db"))
	})
}

func TestSystemKeychainBridgeRejectsSymlinkBelowTrustedAnchor(t *testing.T) {
	anchor := t.TempDir()
	outside := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(outside, "home"), 0o700))
	require.NoError(t, os.Symlink(outside, filepath.Join(anchor, "pivot")))

	_, _, err := openUnlinkedSystemDirectory(anchor, filepath.Join(anchor, "pivot", "home"))
	require.Error(t, err)
}

func TestSystemKeychainBridgeDirectoryOperationsStayOnOpenedParents(t *testing.T) {
	home := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(home, "Library"), 0o700))
	outside := t.TempDir()
	homeDirectory, exists, err := openTestSystemKeychainHome(home)
	require.NoError(t, err)
	require.True(t, exists)
	defer homeDirectory.close()
	library, exists, err := homeDirectory.openDirectory("Library")
	require.NoError(t, err)
	require.True(t, exists)
	defer library.close()
	moved := filepath.Join(home, "Library-opened")
	require.NoError(t, os.Rename(filepath.Join(home, "Library"), moved))
	require.NoError(t, os.Symlink(outside, filepath.Join(home, "Library")))

	keychains, err := library.ensureDirectory("Keychains", 0o700)
	require.NoError(t, err)
	require.NoError(t, keychains.close())
	require.DirExists(t, filepath.Join(moved, "Keychains"))
	require.NoDirExists(t, filepath.Join(outside, "Keychains"))
}

func TestSystemKeychainBridgeCleanupDeletesOnlyCapturedEntry(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	source := filepath.Join(root, "login.keychain-db")
	require.NoError(t, os.WriteFile(source, []byte("source"), 0o600))
	require.NoError(t, linkTestSystemKeychainBridge(home, source))
	target := filepath.Join(home, "Library", "Keychains", "login.keychain-db")
	homeDirectory, exists, err := openTestSystemKeychainHome(home)
	require.NoError(t, err)
	require.True(t, exists)
	defer homeDirectory.close()
	library, exists, err := homeDirectory.openDirectory("Library")
	require.NoError(t, err)
	require.True(t, exists)
	defer library.close()
	keychains, exists, err := library.openDirectory("Keychains")
	require.NoError(t, err)
	require.True(t, exists)
	defer keychains.close()
	captureName, capture, err := createSystemKeychainCaptureDirectory(keychains)
	require.NoError(t, err)
	defer func() {
		_ = capture.close()
		_ = os.RemoveAll(filepath.Join(home, "Library", "Keychains", captureName))
	}()
	require.NoError(t, keychains.renameEntry("login.keychain-db", capture, "entry"))
	require.NoError(t, os.WriteFile(target, []byte("replacement"), 0o600))

	require.NoError(t, removeCapturedSystemKeychainBridge(capture, "entry", source))
	require.FileExists(t, target)
	contents, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "replacement", string(contents))
}

func TestSystemKeychainBridgeCleanupRestoreDoesNotReplaceANewEntry(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	source := filepath.Join(root, "login.keychain-db")
	other := filepath.Join(root, "other.keychain-db")
	require.NoError(t, os.WriteFile(source, []byte("source"), 0o600))
	require.NoError(t, os.WriteFile(other, []byte("other"), 0o600))
	require.NoError(t, linkTestSystemKeychainBridge(home, source))
	target := filepath.Join(home, "Library", "Keychains", "login.keychain-db")
	homeDirectory, exists, err := openTestSystemKeychainHome(home)
	require.NoError(t, err)
	require.True(t, exists)
	defer homeDirectory.close()
	library, exists, err := homeDirectory.openDirectory("Library")
	require.NoError(t, err)
	require.True(t, exists)
	defer library.close()
	keychains, exists, err := library.openDirectory("Keychains")
	require.NoError(t, err)
	require.True(t, exists)
	defer keychains.close()
	captureName, capture, err := createSystemKeychainCaptureDirectory(keychains)
	require.NoError(t, err)
	defer func() {
		_ = capture.close()
		_ = os.RemoveAll(filepath.Join(home, "Library", "Keychains", captureName))
	}()
	require.NoError(t, keychains.renameEntry("login.keychain-db", capture, "entry"))
	require.NoError(t, os.Symlink(other, target))

	require.Error(t, capture.renameEntryNoReplace("entry", keychains, "login.keychain-db"))
	linked, err := os.Readlink(target)
	require.NoError(t, err)
	require.Equal(t, other, linked)
	captured, exists, err := capture.readSymlink("entry")
	require.NoError(t, err)
	require.True(t, exists)
	require.Equal(t, source, captured)
}

func TestScrubExecutionAuthenticationOnlyRemovesAuthorizedKeychainBridge(t *testing.T) {
	home := t.TempDir()
	target := filepath.Join(home, "Library", "Keychains", "login.keychain-db")
	require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o700))
	source := filepath.Join(t.TempDir(), "synthetic.keychain-db")
	require.NoError(t, os.WriteFile(source, []byte("synthetic"), 0o600))
	require.NoError(t, os.Symlink(source, target))

	fixture := &Fixture{AgentType: "antigravity"}
	require.NoError(t, scrubExecutionAuthentication(fixture, home, false))
	linked, err := os.Readlink(target)
	require.NoError(t, err)
	require.Equal(t, source, linked)
	require.FileExists(t, target)
}
