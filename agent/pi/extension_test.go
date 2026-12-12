package agentpi_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentpi "github.com/zoumo/agent-sdk-go/agent/pi"
	"github.com/zoumo/agent-sdk-go/mcp"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestSessionExtensionCleanup(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("ShellEnv uses Pi's bash tool on macOS and Linux")
	}
	exe, err := os.Executable()
	require.NoError(t, err)
	for _, outcome := range []string{"close", "combined", "mcp-conflict", "exit", "alias", "alias-wrong-config", "missing-extension", "process-start-failure"} {
		t.Run(outcome, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("TMPDIR", root)
			t.Setenv("SDK_PI_PROBE_PROCESS", "host")
			t.Setenv("SDK_PI_PROBE_BASE", "inherited")
			t.Setenv("SDK_PI_PROBE_SHELL", "outside-shell")
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			config := agentpi.Config{
				Launch:                 &agentpi.LaunchOptions{Executable: exe, Args: []string{"-test.run=^TestPiSessionExtensionPeer$", "--"}, Env: processenv.Declaration{}.WithOverrides("SDK_PI_PROBE_OUTCOME="+outcome, "SDK_PI_PROBE_PROCESS=core", "PI_CODING_AGENT_DIR="+t.TempDir())},
				EnableInject:           outcome == "combined",
				DisableContextSampling: true,
			}
			if outcome == "process-start-failure" {
				config.Launch.Executable = filepath.Join(root, "missing-executable")
			}
			core := agentpi.New(config)
			capabilities, err := core.Start(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { _ = core.Stop(context.Background()) })
			require.True(t, capabilities.Supports(agent.CapabilityInjectEnvProcess))
			require.True(t, capabilities.Supports(agent.CapabilityInjectEnvShell))
			options := agent.OpenOptions{
				Cwd: root, ProcessEnv: map[string]string{"SDK_PI_PROBE_PROCESS": "session"},
				ShellEnv: map[string]string{"SDK_PI_PROBE_SHELL": "only-shell"},
			}
			var specific agentpi.SessionOptions
			if outcome == "combined" {
				options.Tools.Elicitation = new(true)
				specific = agentpi.SessionOptions{ToolApproval: true, InteractionTimeout: 2 * time.Second}
			}
			if outcome == "combined" || outcome == "mcp-conflict" {
				options.MCPServers = []mcp.Server{{Name: "local", Transport: mcp.TransportStdio, Command: "fixture-mcp"}}
			}
			s, err := core.OpenWithOptions(ctx, options, specific)
			switch outcome {
			case "process-start-failure":
				require.Error(t, err)
			case "missing-extension", "alias-wrong-config":
				require.Nil(t, s)
				require.Equal(t, agent.ErrorUnsupported, agent.CodeOf(err))
			case "mcp-conflict":
				require.Nil(t, s)
				var failure *agent.Error
				require.ErrorAs(t, err, &failure)
				require.Equal(t, agent.ErrorUnsupported, failure.Code)
				require.Equal(t, "pi_mcp_registration_unavailable", failure.Reason)
			default:
				require.NoError(t, err)
				t.Cleanup(func() { _ = s.Close(context.Background()) })
				require.True(t, s.Capabilities().Supports(agent.CapabilityInjectEnvShell))
				if outcome == "combined" {
					require.Implements(t, (*agent.Injector)(nil), s)
					require.True(t, s.EffectiveTools().Elicitation)
					require.True(t, s.Capabilities().Supports(agent.CapabilityPermissionApprovalRequest))
					require.True(t, s.Capabilities().Supports(agent.CapabilityElicitationForm))
					require.True(t, s.Capabilities().Supports(agent.CapabilityToolElicitation))
				}
				if outcome == "close" || outcome == "combined" || outcome == "alias" {
					files, err := filepath.Glob(filepath.Join(root, "agent-sdk-pi-*", "session.ts"))
					require.NoError(t, err)
					require.Len(t, files, 1)
					require.NoError(t, s.Close(ctx))
				} else {
					require.Error(t, s.Wait(ctx))
					require.NoError(t, ctx.Err())
				}
			}
			files, err := filepath.Glob(filepath.Join(root, "agent-sdk-pi-*"))
			require.NoError(t, err)
			assert.Empty(t, files)
			assert.Equal(t, "host", os.Getenv("SDK_PI_PROBE_PROCESS"))
			assert.Equal(t, "outside-shell", os.Getenv("SDK_PI_PROBE_SHELL"))
		})
	}
}

func TestPiSessionMCPModernRegistration(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	for _, mode := range []string{"open", "resume"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("TMPDIR", root)
			t.Setenv("SDK_PI_PROBE_PROCESS", "host")
			t.Setenv("SDK_PI_PROBE_BASE", "inherited")
			t.Setenv("SDK_PI_PROBE_SHELL", "outside-shell")
			receipt := filepath.Join(root, "staged-mcp.json")
			sessionDir := filepath.Join(root, "sessions")
			require.NoError(t, os.Mkdir(sessionDir, 0o700))
			core := agentpi.New(agentpi.Config{
				Launch: &agentpi.LaunchOptions{Executable: exe, Args: []string{"-test.run=^TestPiSessionExtensionPeer$", "--"}, Env: processenv.Declaration{}.WithOverrides(
					"SDK_PI_PROBE_OUTCOME=mcp-modern-"+mode, "SDK_PI_PROBE_PROCESS=core",
					"SDK_PI_PROBE_RECEIPT="+receipt, "PI_CODING_AGENT_DIR="+t.TempDir(),
					"PI_CODING_AGENT_SESSION_DIR="+sessionDir,
				)},
				DisableContextSampling: true,
			})
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			_, err := core.Start(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { _ = core.Stop(context.Background()) })
			options := agent.OpenOptions{
				Cwd: root, ProcessEnv: map[string]string{"SDK_PI_PROBE_PROCESS": "session"},
				ShellEnv: map[string]string{"SDK_PI_PROBE_SHELL": "only-shell"},
				MCPServers: []mcp.Server{
					{
						Name: "local", Transport: mcp.TransportStdio, Command: "fixture-mcp",
						Args: []string{"--stdio"}, Cwd: "/fixtures", Env: []mcp.NamedValue{mcp.Literal("VALUE", "literal-$value")},
					},
					{
						Name: "remote", Transport: mcp.TransportHTTP, URL: "https://example.invalid/mcp",
						Headers:    []mcp.NamedValue{mcp.Literal("X-Probe", "fixture")},
						EnvHeaders: map[string]string{"X-Token": "FIXTURE_TOKEN"},
					},
				},
			}
			var session agent.Session
			if mode == "open" {
				session, err = core.Open(ctx, options)
			} else {
				header, marshalErr := json.Marshal(map[string]any{
					"type": "session", "id": "extension-test", "cwd": root,
				})
				require.NoError(t, marshalErr)
				require.NoError(t, os.WriteFile(filepath.Join(sessionDir, "saved.jsonl"), append(header, '\n'), 0o600))
				session, err = core.Resume(ctx, agent.ResumeOptions{SessionID: "extension-test", OpenOptions: options})
			}
			require.NoError(t, err)
			require.NoError(t, session.Close(ctx))
			staged, err := os.ReadFile(receipt)
			require.NoError(t, err)
			var config struct {
				MCPServers []struct {
					Name   string `json:"name"`
					Config struct {
						Protocol string `json:"protocol"`
					} `json:"config"`
				} `json:"mcpServers"`
			}
			require.NoError(t, json.Unmarshal(staged, &config))
			require.Len(t, config.MCPServers, 2)
			for _, server := range config.MCPServers {
				assert.Equal(t, "2026-07-28", server.Config.Protocol, server.Name)
			}
		})
	}
}

func TestRestrictedSessionRejectsShellEnv(t *testing.T) {
	core := agentpi.New(agentpi.Config{Launch: &agentpi.LaunchOptions{Executable: filepath.Join(t.TempDir(), "unreachable")}})
	ctx := t.Context()
	_, err := core.Start(ctx)
	require.NoError(t, err)
	_, err = core.Open(ctx, agent.OpenOptions{
		Cwd: t.TempDir(), ShellEnv: map[string]string{"SDK_PI_PROBE_SHELL": "only-shell"},
		Tools: agent.ToolOptions{RestrictLocal: true},
	})
	require.Equal(t, agent.ErrorUnsupported, agent.CodeOf(err))
	require.NoError(t, core.Stop(ctx))
}

func TestPiSessionExtensionPeer(t *testing.T) {
	outcome := os.Getenv("SDK_PI_PROBE_OUTCOME")
	if outcome == "" {
		return
	}
	if err := runExtensionPeer(outcome); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func runExtensionPeer(outcome string) error {
	mcpModern := outcome == "mcp-modern-open" || outcome == "mcp-modern-resume"
	index := slices.Index(os.Args, "-e")
	if slices.Contains(os.Args, "--no-extensions") || slices.Contains(os.Args, "-ne") {
		return errors.New("SDK disabled automatic extension discovery")
	}
	if index < 0 || index+1 >= len(os.Args) {
		return errors.New("missing explicit extension argv")
	}
	if os.Getenv("SDK_PI_PROBE_PROCESS") != "session" || os.Getenv("SDK_PI_PROBE_BASE") != "inherited" ||
		os.Getenv("SDK_PI_PROBE_SHELL") != "outside-shell" {
		return errors.New("unexpected Pi process environment")
	}
	path := os.Args[index+1]
	var paths []string
	for i, arg := range os.Args[:len(os.Args)-1] {
		if arg == "-e" {
			paths = append(paths, os.Args[i+1])
		}
	}
	want := []string{path}
	if outcome == "combined" || outcome == "mcp-conflict" || mcpModern {
		want = append(want, "builtin:mcp", "builtin:codemode", "builtin:tool-search")
	}
	if !slices.Equal(paths, want) {
		return fmt.Errorf("unexpected explicit extensions: got %v, want %v", paths, want)
	}
	configPath := filepath.Join(filepath.Dir(path), "session.json")
	for file, want := range map[string]os.FileMode{filepath.Dir(path): 0o700, path: 0o600, configPath: 0o600} {
		info, err := os.Stat(file)
		if err != nil || info.Mode().Perm()&^want != 0 {
			return fmt.Errorf("invalid staged permission for %s", filepath.Base(file))
		}
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}
	var config struct {
		ShellEnv   map[string]string `json:"shellEnv"`
		MCPServers []struct {
			Name   string `json:"name"`
			Config struct {
				Protocol string            `json:"protocol"`
				Type     string            `json:"type"`
				Command  string            `json:"command"`
				Args     []string          `json:"args"`
				Env      map[string]string `json:"env"`
				Cwd      string            `json:"cwd"`
				URL      string            `json:"url"`
				Headers  map[string]string `json:"headers"`
			} `json:"config"`
		} `json:"mcpServers"`
		Inject               bool  `json:"inject"`
		ToolApproval         bool  `json:"toolApproval"`
		Elicitation          bool  `json:"elicitation"`
		InteractionTimeoutMS int64 `json:"interactionTimeoutMs"`
	}
	if err := json.Unmarshal(data, &config); err != nil || config.ShellEnv["SDK_PI_PROBE_SHELL"] != "only-shell" {
		return errors.New("the private config did not carry ShellEnv")
	}
	if outcome == "combined" &&
		(len(config.MCPServers) != 1 || config.MCPServers[0].Name != "local" ||
			!config.Inject || !config.ToolApproval || !config.Elicitation || config.InteractionTimeoutMS != 2000) {
		return errors.New("the private config did not carry all requested extension settings")
	}
	if mcpModern {
		if len(config.MCPServers) != 2 || config.MCPServers[0].Name != "local" || config.MCPServers[1].Name != "remote" {
			return errors.New("the private config did not carry both MCP servers")
		}
		local, remote := config.MCPServers[0].Config, config.MCPServers[1].Config
		if local.Protocol != "2026-07-28" || remote.Protocol != "2026-07-28" {
			return fmt.Errorf("MCP servers did not select 2026-07-28: %q, %q", local.Protocol, remote.Protocol)
		}
		if local.Type != "stdio" || local.Command != "fixture-mcp" || !slices.Equal(local.Args, []string{"--stdio"}) ||
			local.Cwd != "/fixtures" || local.Env["VALUE"] != "literal-$$value" {
			return errors.New("the private config did not preserve the stdio mapping")
		}
		if remote.Type != "http" || remote.URL != "https://example.invalid/mcp" ||
			remote.Headers["X-Probe"] != "fixture" || remote.Headers["X-Token"] != "${FIXTURE_TOKEN}" {
			return errors.New("the private config did not preserve the HTTP mapping")
		}
		if receipt := os.Getenv("SDK_PI_PROBE_RECEIPT"); receipt != "" {
			if err := os.WriteFile(receipt, data, 0o600); err != nil {
				return err
			}
		}
	}
	if outcome == "alias" || outcome == "alias-wrong-config" {
		aliasDir, err := os.MkdirTemp(filepath.Dir(filepath.Dir(path)), "source-alias-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(aliasDir)
		alias := filepath.Join(aliasDir, filepath.Base(path))
		if err := os.Symlink(path, alias); err != nil {
			return err
		}
		configAlias := filepath.Join(aliasDir, "session.json")
		if outcome == "alias-wrong-config" {
			// Identical contents are insufficient to establish file identity.
			if err := os.WriteFile(configAlias, data, 0o600); err != nil {
				return err
			}
		} else if err := os.Symlink(configPath, configAlias); err != nil {
			return err
		}
		path = alias
	}
	scanner := bufio.NewScanner(os.Stdin)
	writer := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var request struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
			return err
		}
		var result any
		switch request.Type {
		case "get_state":
			if outcome == "combined" || outcome == "mcp-conflict" {
				owner := path
				if outcome == "combined" {
					owner = "/another/extension.ts"
				}
				if err := writer.Encode(map[string]string{"type": "extension_error", "event": "register_mcp_server", "extensionPath": owner}); err != nil {
					return err
				}
			}
			result = map[string]string{"sessionId": "extension-test"}
		case "get_commands":
			commands := []any{}
			if outcome != "missing-extension" {
				commands = append(commands, map[string]any{
					"name": "agent-sdk-session-ready", "source": "extension", "sourceInfo": map[string]string{"path": path},
				})
			}
			if outcome == "combined" {
				commands = append(commands, map[string]any{
					"name": "agent-sdk-inject", "source": "extension", "sourceInfo": map[string]string{"path": path},
				})
			}
			result = map[string]any{"commands": commands}
		default:
			return fmt.Errorf("unexpected command %q", request.Type)
		}
		if err := writer.Encode(map[string]any{
			"id": request.ID, "type": "response", "command": request.Type, "success": true, "data": result,
		}); err != nil {
			return err
		}
		if outcome == "exit" && request.Type == "get_commands" {
			return nil
		}
	}
	return scanner.Err()
}
