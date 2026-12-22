package record

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

type modelFailureFixture struct {
	server *http.Server
	done   chan error
	config string
	calls  atomic.Int32
	reject atomic.Bool
}

func startModelFailureFixture(ctx context.Context, execution lifecycle.Execution, provider string) (*modelFailureFixture, error) {
	var config net.ListenConfig
	listener, err := config.Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	baseURL := "http://" + listener.Addr().String() + "/v1"
	name, payload, err := failureModelConfig(provider, baseURL)
	if err != nil {
		return nil, errors.Join(err, listener.Close())
	}
	path := filepath.Join(execution.Config, name)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, errors.Join(err, listener.Close())
	}
	_, writeErr := file.Write(payload)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return nil, errors.Join(err, os.Remove(path), listener.Close())
	}
	fixture := &modelFailureFixture{config: path, done: make(chan error, 1)}
	endpoint, field := "/v1/responses", "input"
	if provider == "pi" {
		endpoint, field = "/v1/chat/completions", "messages"
	}
	fixture.server = &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      5 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body tool.Object
			decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
			if r.Method != http.MethodPost || r.URL.Path != endpoint || r.URL.RawQuery != "" ||
				decoder.Decode(&body) != nil || body["model"] != corpus.ModelFailureModel ||
				body["stream"] != true || !failurePrompt(body[field]) || fixture.calls.Add(1) != 1 {
				fixture.reject.Store(true)
				http.Error(w, "unexpected loopback request", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"` + corpus.ModelFailureMarker + `","type":"invalid_request_error","code":"invalid_request"}}`))
		}),
	}
	go func() {
		err := fixture.server.Serve(listener)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		fixture.done <- err
	}()
	return fixture, nil
}

func failurePrompt(input any) bool {
	for _, row := range tool.Array(input) {
		message := tool.Obj(row)
		if message["role"] != "user" {
			continue
		}
		if message["content"] == corpus.ModelFailurePrompt {
			return true
		}
		for _, block := range tool.Array(message["content"]) {
			if tool.Obj(block)["text"] == corpus.ModelFailurePrompt {
				return true
			}
		}
	}
	return false
}

func failureModelConfig(provider, baseURL string) (string, []byte, error) {
	switch provider {
	case "codex":
		return "config.toml", fmt.Appendf(nil, `model_provider = "fixture065"
web_search = "disabled"
[model_providers.fixture065]
name = "fixture065"
base_url = %q
wire_api = "responses"
request_max_retries = 0
stream_max_retries = 0
`, baseURL), nil
	case "pi":
		data, err := json.Marshal(tool.Object{"providers": tool.Object{"fixture065": tool.Object{
			"baseUrl": baseURL, "api": "openai-completions", "apiKey": "loopback-only",
			"models": []tool.Object{{"id": corpus.ModelFailureModel}},
		}}})
		return "models.json", data, err
	default:
		return "", nil, fmt.Errorf("unsupported loopback failure provider %q", provider)
	}
}

func (f *modelFailureFixture) verify() error {
	if f.calls.Load() != 1 || f.reject.Load() {
		return errors.New("expected exactly one matching loopback model request")
	}
	return nil
}

func (f *modelFailureFixture) close() error {
	err := errors.Join(f.server.Close(), <-f.done, os.Remove(f.config))
	if err != nil {
		return fmt.Errorf("close model failure fixture: %w", err)
	}
	return nil
}

func loopbackEnvironment(execution lifecycle.Execution) map[string]string {
	// Only prepared filesystem slots and the executable search path are
	// needed. Never pass through host authentication, proxies or loaders.
	env := map[string]string{
		"HOME":            execution.Home,
		"TMPDIR":          execution.Tmp,
		"TMP":             execution.Tmp,
		"TEMP":            execution.Tmp,
		"PATH":            execution.RuntimeEnv["PATH"],
		"LANG":            "C.UTF-8",
		"XDG_CONFIG_HOME": filepath.Join(execution.Home, ".config"),
		"XDG_CACHE_HOME":  filepath.Join(execution.Home, ".cache"),
		"XDG_DATA_HOME":   filepath.Join(execution.Home, ".local", "share"),
		"XDG_STATE_HOME":  filepath.Join(execution.Home, ".local", "state"),
	}
	env["CODEX_HOME"] = execution.Config
	env["PI_CODING_AGENT_DIR"] = execution.Config
	return env
}
