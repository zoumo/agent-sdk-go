package pi_test

import (
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/pi"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestHistoryScopeUsesNativeDirectoryPrecedence(t *testing.T) {
	cwd, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	home := t.TempDir()
	project := filepath.Join(cwd, ".pi", "settings.json")
	global := filepath.Join(cwd, "relative-agent", "settings.json")
	require.NoError(t, os.Mkdir(filepath.Dir(project), 0o700))
	require.NoError(t, os.Mkdir(filepath.Dir(global), 0o700))
	homeKey := "HOME"
	if runtime.GOOS == "windows" {
		homeKey = "USERPROFILE"
	}
	t.Setenv(homeKey, t.TempDir())
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", t.TempDir())
	encodedPath := "--" + strings.NewReplacer("/", "-", `\`, "-", ":", "-").Replace(strings.TrimPrefix(cwd, "/")) + "--"
	for _, test := range []struct {
		name, flag, env, agentDir, project, global, want string
	}{
		{name: "flag before environment", flag: "path with spaces ", env: "ignored", project: "{", want: filepath.Join(cwd, "path with spaces ")},
		{name: "environment uses effective home", env: "~/env", project: "{", want: filepath.Join(home, "env")},
		{name: "project settings before global", agentDir: "relative-agent", project: "\uFEFF{\"sessionDir\":\"./project-sessions\"}", global: `{"sessionDir":"global-sessions"}`, want: filepath.Join(cwd, "project-sessions")},
		{name: "relative global settings are relative to cwd", agentDir: "relative-agent", project: `{}`, global: `{"sessionDir":"global-sessions"}`, want: filepath.Join(cwd, "global-sessions")},
		{name: "tilde from settings", agentDir: "relative-agent", global: `{"sessionDir":"~/global-sessions"}`, want: filepath.Join(home, "global-sessions")},
		{name: "project empty overrides global", agentDir: "relative-agent", project: `{"sessionDir":""}`, global: `{"sessionDir":"ignored"}`, want: filepath.Join(cwd, "relative-agent", "sessions", encodedPath)},
		{name: "project null overrides global", agentDir: "relative-agent", project: `{"sessionDir":null}`, global: `{"sessionDir":"ignored"}`, want: filepath.Join(cwd, "relative-agent", "sessions", encodedPath)},
		{name: "agent directory uses effective home", agentDir: "~/agent", want: filepath.Join(home, "agent", "sessions", encodedPath)},
		{name: "project default uses effective home", want: filepath.Join(home, ".pi", "agent", "sessions", encodedPath)},
		{name: "invalid selected setting", agentDir: "relative-agent", project: `{"sessionDir":{}}`, global: `{"sessionDir":"ignored"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(project, []byte(test.project), 0o600))
			require.NoError(t, os.WriteFile(global, []byte(test.global), 0o600))
			options := pi.Options{Cwd: cwd, SessionDir: test.flag, Env: processenv.Declaration{}.WithOverrides(
				homeKey+"="+home, "PI_CODING_AGENT_DIR="+test.agentDir, "PI_CODING_AGENT_SESSION_DIR="+test.env,
			)}
			scope, err := options.HistoryScope()
			if test.want == "" {
				require.ErrorContains(t, err, "invalid sessionDir")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, pi.HistoryScope{Cwd: cwd, SessionDir: test.want}, scope)
			assert.NoDirExists(t, scope.SessionDir)
			assert.NoDirExists(t, project+".lock")
			assert.NoDirExists(t, global+".lock")
		})
	}
}

func TestHistoryScopeFileURLAndPhysicalWorkspace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires unprivileged directory symlinks")
	}
	physical, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	cwd := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Symlink(physical, cwd))
	want := filepath.Join(physical, "has spaces")
	options := pi.Options{Cwd: cwd, Env: processenv.Complete(nil), SessionDir: (&url.URL{Scheme: "file", Path: want}).String()}
	scope, err := options.HistoryScope()
	require.NoError(t, err)
	assert.Equal(t, pi.HistoryScope{Cwd: cwd, SessionDir: want}, scope)
	options.SessionDir = "has spaces"
	scope, err = options.HistoryScope()
	require.NoError(t, err)
	assert.Equal(t, want, scope.SessionDir)

	options.SessionDir = ""
	options.Env = processenv.Declaration{}.WithOverrides("PI_CODING_AGENT_DIR=agent")
	scope, err = options.HistoryScope()
	require.NoError(t, err)
	key := strings.NewReplacer("/", "-", `\`, "-", ":", "-").Replace(strings.TrimPrefix(physical, "/"))
	assert.Equal(t, filepath.Join(physical, "agent", "sessions", "--"+key+"--"), scope.SessionDir)
	options.SessionDir = "file://remote.invalid/path"
	_, err = options.HistoryScope()
	require.ErrorContains(t, err, "invalid native file URL")
}

func TestHistoryScopeNeverFallsBackToHostHome(t *testing.T) {
	homeKey := "HOME"
	if runtime.GOOS == "windows" {
		homeKey = "USERPROFILE"
	}
	t.Setenv(homeKey, t.TempDir())
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	options := pi.Options{Cwd: t.TempDir(), Env: processenv.Declaration{}.WithOverrides(homeKey + "=")}
	_, err := options.HistoryScope()
	require.ErrorContains(t, err, "effective "+homeKey)
	options.Env = processenv.Complete(nil)
	_, err = options.HistoryScope()
	require.ErrorContains(t, err, "effective "+homeKey)
	options.SessionDir = "~/saved"
	_, err = options.HistoryScope()
	require.ErrorContains(t, err, "effective "+homeKey)
}
