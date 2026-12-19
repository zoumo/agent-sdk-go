package e2e_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/opencode"
	"github.com/zoumo/agent-sdk-go/mcp"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestLiveResumeAfterRestart(t *testing.T) {
	ctx, bin, dir, env := liveProject(t)
	var mu sync.Mutex
	var token string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		token = r.Header.Get("Authorization")
		mu.Unlock()
		serveMCP(w, r)
	}))
	t.Cleanup(server.Close)
	file := filepath.Join(filepath.Dir(dir), "credential.env")
	opts := agent.OpenOptions{
		Cwd:                    dir,
		Config:                 agent.SessionConfig{Model: "magpie/group/free-worker"},
		AdditionalSystemPrompt: "When asked for the label reply exactly ALPHA.",
		MCPServers: []mcp.Server{{
			Name:      "demo",
			Transport: mcp.TransportHTTP,
			URL:       server.URL,
			Headers: []mcp.NamedValue{{
				Name:      "Authorization",
				ValueFrom: &mcp.ValueSource{FileKeyRef: &mcp.FileKeyRef{Path: file, Key: "TOKEN"}},
			}},
		}},
	}
	var id string
	for _, label := range []string{"ALPHA", "BETA"} {
		require.NoError(t, os.WriteFile(file, []byte("TOKEN='Bearer "+label+"'\n"), 0o600))
		core := agentopencode.New(agentopencode.Config{Launch: &agentopencode.LaunchOptions{Executable: bin, Dir: dir, Env: processenv.Complete(env)}})
		_, err := core.Start(ctx)
		require.NoError(t, err)
		t.Cleanup(func() { _ = core.Stop(context.Background()) })
		var s agent.Session
		if id == "" {
			s, err = core.Open(ctx, opts)
			require.NoError(t, err)
			id = s.ID()
		} else {
			opts.AdditionalSystemPrompt = "When asked for the label reply exactly BETA."
			s, err = core.Resume(ctx, agent.ResumeOptions{SessionID: id, OpenOptions: opts})
			require.NoError(t, err)
			require.Equal(t, id, s.ID())
		}
		t.Cleanup(func() { _ = s.Close(context.Background()) })
		mu.Lock()
		got := token
		mu.Unlock()
		require.Equal(t, "Bearer "+label, got)
		_, err = s.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "What is the current label? Do not use tools."}}}})
		require.NoError(t, err)
		requireReply(t, ctx, s, label)
		require.NoError(t, s.Close(ctx))
		require.NoError(t, s.Close(ctx))
		require.NoError(t, core.Stop(ctx))
		require.NoError(t, core.Wait(ctx))
	}
}
