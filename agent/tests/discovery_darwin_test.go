package agent_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	codex "github.com/zoumo/agent-sdk-go/agent/codex"
)

func TestDiscoverExtendedACL(t *testing.T) {
	for _, name := range []string{"entry", "parent", "link", "link target", "target parent", "interpreter", "node", "node interpreter"} {
		t.Run(name, func(t *testing.T) {
			bin, later, target := t.TempDir(), t.TempDir(), t.TempDir()
			marker := filepath.Join(bin, "started")
			body := fmt.Sprintf("touch %q\necho 'codex-cli 0.179.0'\n", marker)
			program := writeDiscoveryCLI(t, bin, "codex", body)
			writeDiscoveryCLI(t, later, "codex", body)
			path, grant := program, "write"
			switch name {
			case "parent":
				path, grant = bin, "delete_child"
			case "link", "link target", "target parent":
				path = writeDiscoveryCLI(t, target, "binary", body)
				require.NoError(t, os.Remove(program))
				require.NoError(t, os.Symlink(path, program))
				switch name {
				case "link":
					path, grant = program, "delete"
				case "target parent":
					path, grant = target, "add_file"
				}
			case "interpreter":
				path = writeDiscoveryCLI(t, target, "interpreter", body)
				require.NoError(t, os.WriteFile(program, []byte("#!"+path+"\n"+body), 0o700))
			case "node", "node interpreter":
				require.NoError(t, os.WriteFile(program, []byte("#!/usr/bin/env node\n"+body), 0o700))
				path = writeDiscoveryCLI(t, bin, "node", body)
				if name == "node interpreter" {
					interpreter := writeDiscoveryCLI(t, target, "interpreter", body)
					require.NoError(t, os.WriteFile(path, []byte("#!"+interpreter+"\n"+body), 0o700))
					path = interpreter
				}
			}
			addDiscoveryACL(t, path, "everyone allow "+grant)
			t.Setenv("PATH", bin+":"+later)
			for _, pathOnly := range []bool{true, false} {
				found, err := codex.Discover(t.Context(), agent.DiscoverOptions{PathOnly: pathOnly})
				requireDiscoveryFailure(t, found, err, agent.ErrorFailedPrecondition, "discovery_untrusted_path")
				require.NoFileExists(t, marker)
			}
		})
	}

	t.Run("recheck after version", func(t *testing.T) {
		bin := t.TempDir()
		program := writeDiscoveryCLI(t, bin, "codex", "/bin/chmod +a 'everyone allow write' \"$0\"\necho 'codex-cli 0.179.0'\n")
		t.Cleanup(func() {
			require.NoError(t, exec.CommandContext(context.WithoutCancel(t.Context()), "/bin/chmod", "-N", program).Run())
		})
		t.Setenv("PATH", bin)
		found, err := codex.Discover(t.Context(), agent.DiscoverOptions{})
		requireDiscoveryFailure(t, found, err, agent.ErrorFailedPrecondition, "discovery_untrusted_path")
	})

	t.Run("restrictive home permits shim", func(t *testing.T) {
		home := t.TempDir()
		addDiscoveryACL(t, home, "everyone deny delete")
		bin := filepath.Join(home, "bin")
		require.NoError(t, os.Mkdir(bin, 0o700))
		program := writeDiscoveryCLI(t, bin, "codex", "echo 'codex-cli 0.179.0'\n")
		addDiscoveryACL(t, program, "everyone allow read")
		t.Setenv("HOME", home)
		t.Chdir(home)
		t.Setenv("PATH", bin)
		found, err := codex.Discover(t.Context(), agent.DiscoverOptions{PathOnly: true})
		require.NoError(t, err)
		require.Equal(t, agent.Installation{Executable: program}, found)
		found, err = codex.Discover(t.Context(), agent.DiscoverOptions{})
		require.NoError(t, err)
		require.Equal(t, agent.Installation{Executable: program, Version: "0.179.0"}, found)
	})
}

func addDiscoveryACL(t *testing.T, path, rule string) {
	t.Helper()
	output, err := exec.CommandContext(t.Context(), "/bin/chmod", "-h", "+a", rule, path).CombinedOutput()
	require.NoError(t, err, "%s", output)
	t.Cleanup(func() {
		output, err := exec.CommandContext(context.WithoutCancel(t.Context()), "/bin/chmod", "-h", "-N", path).CombinedOutput()
		require.NoError(t, err, "%s", output)
	})
}
