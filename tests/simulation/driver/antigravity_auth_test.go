package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	adapter "github.com/zoumo/agent-sdk-go/agent/antigravity"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
)

const (
	antigravityAuthSession = "controlled-antigravity-session"
	antigravityLegacyModel = "legacy-api-key-model"
)

func TestAntigravityPlanAuthModeReachesPublicSDKSequence(t *testing.T) {
	for _, tc := range []struct {
		name             string
		authMode         string
		model            string
		wantAuthenticate bool
	}{
		{
			name:             "api-key legacy plan without authMode",
			model:            antigravityLegacyModel,
			wantAuthenticate: true,
		},
		{
			name:     "official login 044",
			authMode: "official-login",
			model:    "gemini-helium",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			planData := map[string]any{
				"caseId": "SDK-CASE-044",
				"model":  tc.model,
			}
			if tc.authMode != "" {
				planData["authMode"] = tc.authMode
			}
			writeAntigravityAuthJSON(t, filepath.Join(root, "plan.json"), planData)

			plan, err := readAntigravityPlan(root)
			require.NoError(t, err)
			config, err := plan.coreConfig(plan.transportLimits())
			require.NoError(t, err)

			peerOutput, sdkInput := io.Pipe()
			sdkOutput, peerInput := io.Pipe()
			config.ClientFactory = func(_ context.Context, _ native.ProcessOptions) (*native.Client, error) {
				return native.Attach(sdkInput, sdkOutput, native.ConnectionOptions{ElicitationForm: true})
			}
			peerResult := make(chan error, 1)
			go func() {
				peerResult <- serveAntigravityAuthSequence(peerOutput, peerInput, tc.wantAuthenticate, tc.model, root)
			}()

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			core := adapter.New(config)
			_, err = core.Start(ctx)
			require.NoError(t, err)
			session, err := core.Open(ctx, agent.OpenOptions{
				Cwd: root, Config: agent.SessionConfig{Model: tc.model},
				PermissionPreset: agent.PermissionPresetManualReview,
			})
			require.NoError(t, err)
			require.NoError(t, session.Close(context.WithoutCancel(ctx)))
			require.NoError(t, core.Stop(context.WithoutCancel(ctx)))
			require.NoError(t, <-peerResult)
		})
	}
}

func TestAntigravityAuthModeRejectsUnknownAndOutOfScopePlansBeforeMockRun(t *testing.T) {
	for _, tc := range []struct {
		name     string
		plan     map[string]any
		contains string
	}{
		{
			name:     "unknown mode",
			plan:     map[string]any{"caseId": "SDK-CASE-044", "authMode": "browser-password", "model": "gemini-helium"},
			contains: "unknown authMode",
		},
		{
			name:     "explicit legacy mode is not a plan value",
			plan:     map[string]any{"caseId": "SDK-CASE-044", "authMode": "gemini-api-key", "model": "gemini-helium"},
			contains: "unknown authMode",
		},
		{
			name:     "official login outside 044",
			plan:     map[string]any{"caseId": "SDK-CASE-045", "authMode": "official-login", "model": "gemini-helium"},
			contains: "unavailable for \"SDK-CASE-045\"",
		},
		{
			name:     "official login with different model",
			plan:     map[string]any{"caseId": "SDK-CASE-044", "authMode": "official-login", "model": "gemini-pro"},
			contains: "requires model \"gemini-helium\"",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeAntigravityAuthJSON(t, filepath.Join(root, "plan.json"), tc.plan)
			err := acceptAntigravity(context.Background(), root, nil, &bytes.Buffer{})
			require.ErrorContains(t, err, tc.contains)
		})
	}
}

func serveAntigravityAuthSequence(reader io.ReadCloser, writer io.WriteCloser, authenticate bool, model, cwd string) error {
	defer reader.Close()
	defer writer.Close()
	decoder := json.NewDecoder(bufio.NewReader(reader))
	encoder := json.NewEncoder(writer)
	expected := []string{"initialize"}
	if authenticate {
		expected = append(expected, "authenticate")
	}
	expected = append(expected, "session/new", "session/set_mode", "session/set_config_option")

	for _, method := range expected {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := decoder.Decode(&request); err != nil {
			return fmt.Errorf("read %s request: %w", method, err)
		}
		if request.Method != method {
			return fmt.Errorf("expected %s request, got %s", method, request.Method)
		}
		if err := validateAntigravityAuthRequest(method, string(request.Params), model, cwd); err != nil {
			return err
		}
		if err := encoder.Encode(map[string]any{
			"jsonrpc": "2.0", "id": request.ID, "result": antigravityAuthResponse(method, model),
		}); err != nil {
			return fmt.Errorf("write %s response: %w", method, err)
		}
	}

	var extra struct {
		Method string `json:"method"`
	}
	err := decoder.Decode(&extra)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read unexpected request: %w", err)
	}
	return fmt.Errorf("unexpected request %s after session setup", extra.Method)
}

func validateAntigravityAuthRequest(method, raw, model, cwd string) error {
	var params struct {
		MethodID    string `json:"methodId"`
		Cwd         string `json:"cwd"`
		SessionID   string `json:"sessionId"`
		ModeID      string `json:"modeId"`
		ConfigID    string `json:"configId"`
		ConfigValue string `json:"value"`
		MCPServers  []any  `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(raw), &params); err != nil {
		return fmt.Errorf("decode %s params: %w", method, err)
	}
	switch method {
	case "authenticate":
		if params.MethodID != "gemini-api-key" {
			return fmt.Errorf("authenticate method = %q", params.MethodID)
		}
	case "session/new":
		if params.Cwd != cwd || len(params.MCPServers) != 0 {
			return fmt.Errorf("session/new params changed: cwd=%q mcpServers=%v", params.Cwd, params.MCPServers)
		}
	case "session/set_mode":
		if params.SessionID != antigravityAuthSession || params.ModeID != "default" {
			return fmt.Errorf("session/set_mode params changed: session=%q mode=%q", params.SessionID, params.ModeID)
		}
	case "session/set_config_option":
		if params.SessionID != antigravityAuthSession || params.ConfigID != "model" || params.ConfigValue != model {
			return fmt.Errorf("session/set_config_option model changed: session=%q config=%q value=%q", params.SessionID, params.ConfigID, params.ConfigValue)
		}
	}
	return nil
}

func antigravityAuthResponse(method, model string) any {
	switch method {
	case "initialize":
		return map[string]any{
			"protocolVersion": 1,
			"authMethods":     []any{map[string]any{"id": "gemini-api-key"}},
			"agentCapabilities": map[string]any{
				"loadSession": true,
			},
		}
	case "session/new":
		return map[string]any{"sessionId": antigravityAuthSession}
	case "session/set_config_option":
		return map[string]any{
			"configOptions": []any{map[string]any{
				"id": "model", "name": "Model", "type": "select", "currentValue": model,
			}},
		}
	default:
		return map[string]any{}
	}
}

func writeAntigravityAuthJSON(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, data, 0o600))
}
