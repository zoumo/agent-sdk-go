package agentpi_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentpi "github.com/zoumo/agent-sdk-go/agent/pi"
)

type usagePeerScript struct {
	Stats        []usagePeerStats  `json:"stats"`
	PromptEvents []json.RawMessage `json:"promptEvents"`
}

type usagePeerStats struct {
	Error          string            `json:"error"`
	Hold           bool              `json:"hold"`
	BeforeResponse []json.RawMessage `json:"beforeResponse"`
	Data           json.RawMessage   `json:"data"`
}

type usagePeerCommand struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Provider string `json:"provider"`
	ModelID  string `json:"modelId"`
}

func TestPiUsagePeer(t *testing.T) {
	if os.Getenv("SDK_PI_USAGE_PEER") != "1" {
		return
	}
	serveUsagePeer()
	os.Exit(0)
}

func serveUsagePeer() {
	data, err := os.ReadFile(os.Getenv("SDK_PI_USAGE_SCRIPT"))
	if err != nil {
		os.Exit(41)
	}
	var script usagePeerScript
	if err := json.Unmarshal(data, &script); err != nil {
		os.Exit(42)
	}
	logPath := os.Getenv("SDK_PI_USAGE_LOG")
	holdPath := os.Getenv("SDK_PI_USAGE_HOLD")
	statsIndex := 0
	scanner := bufio.NewScanner(os.Stdin)
	writer := usagePeerWriter{encoder: json.NewEncoder(os.Stdout)}
	for scanner.Scan() {
		var command usagePeerCommand
		if err := json.Unmarshal(scanner.Bytes(), &command); err != nil {
			os.Exit(43)
		}
		appendUsagePeerLog(logPath, command.Type)
		response := map[string]any{
			"type": "response", "id": command.ID, "command": command.Type, "success": true,
		}
		switch command.Type {
		case "get_state":
			response["data"] = map[string]any{"sessionId": "01-test", "isStreaming": false}
		case "get_session_stats":
			stats := usagePeerStats{Data: json.RawMessage(`{"sessionId":"01-test","tokens":{"total":0}}`)}
			if statsIndex < len(script.Stats) {
				stats = script.Stats[statsIndex]
			}
			statsIndex++
			for _, event := range stats.BeforeResponse {
				if err := writer.Event(event); err != nil {
					os.Exit(44)
				}
			}
			if stats.Error != "" {
				response["success"] = false
				response["error"] = stats.Error
			} else {
				response["data"] = stats.Data
			}
			if stats.Hold {
				held := response
				go func() {
					if !waitUsagePeerFile(holdPath) {
						os.Exit(53)
					}
					if err := writer.Encode(held); err != nil {
						os.Exit(54)
					}
				}()
				continue
			}
		case "prompt":
			response["data"] = map[string]string{"disposition": "started"}
		case "set_model":
			if command.Provider == "" || command.ModelID == "" {
				os.Exit(45)
			}
		case "abort":
		default:
			os.Exit(46)
		}
		if err := writer.Encode(response); err != nil {
			os.Exit(47)
		}
		if command.Type == "prompt" {
			for _, event := range script.PromptEvents {
				if err := writer.Event(event); err != nil {
					os.Exit(48)
				}
			}
		}
	}
	if scanner.Err() != nil {
		os.Exit(49)
	}
}

type usagePeerWriter struct {
	mu      sync.Mutex
	encoder *json.Encoder
}

func (w *usagePeerWriter) Encode(value any) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.encoder.Encode(value)
}

func (w *usagePeerWriter) Event(raw json.RawMessage) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err := os.Stdout.Write(append(append([]byte(nil), raw...), '\n'))
	return err
}

func waitUsagePeerFile(path string) bool {
	if path == "" {
		return false
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

func appendUsagePeerLog(path, command string) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		os.Exit(50)
	}
	if _, err := fmt.Fprintln(file, command); err != nil {
		_ = file.Close()
		os.Exit(51)
	}
	if err := file.Close(); err != nil {
		os.Exit(52)
	}
}

type usageFixture struct {
	ctx      context.Context
	core     *agentpi.Core
	session  agent.Session
	stream   agent.EventStream
	dir      string
	cwd      string
	logPath  string
	holdPath string
}

func newUsageFixture(t *testing.T, script usagePeerScript, resume, disable bool) usageFixture {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	dir, cwd := t.TempDir(), t.TempDir()
	if resume {
		require.NoError(t, os.WriteFile(
			filepath.Join(dir, "saved.jsonl"),
			fmt.Appendf(nil, `{"type":"session","id":"01-test","cwd":%q}`+"\n", cwd),
			0o600,
		))
	}
	scriptData, err := json.Marshal(script)
	require.NoError(t, err)
	scriptPath := filepath.Join(t.TempDir(), "usage.json")
	require.NoError(t, os.WriteFile(scriptPath, scriptData, 0o600))
	logPath := filepath.Join(t.TempDir(), "commands.log")
	holdPath := filepath.Join(t.TempDir(), "release")
	core := agentpi.New(agentpi.Config{
		CLIPath: exe, Args: []string{"-test.run=^TestPiUsagePeer$", "--"},
		Env: []string{
			"SDK_PI_USAGE_PEER=1",
			"SDK_PI_USAGE_SCRIPT=" + scriptPath,
			"SDK_PI_USAGE_LOG=" + logPath,
			"SDK_PI_USAGE_HOLD=" + holdPath,
		},
		SessionDir: dir, Provider: "magpie", DisableContextSampling: disable,
	})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	_, err = core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = core.Stop(context.Background()) })
	options := agent.OpenOptions{Cwd: cwd}
	var session agent.Session
	if resume {
		session, err = core.Resume(ctx, agent.ResumeOptions{SessionID: "01-test", OpenOptions: options})
	} else {
		session, err = core.Open(ctx, options)
	}
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close(context.Background()) })
	stream, err := session.Events()
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.WriteFile(holdPath, nil, 0o600) })
	return usageFixture{ctx: ctx, core: core, session: session, stream: stream, dir: dir, cwd: cwd, logPath: logPath, holdPath: holdPath}
}

func (f usageFixture) nextUsage(t *testing.T) agent.UsageUpdatePayload {
	t.Helper()
	for {
		event, err := f.stream.Next(f.ctx)
		require.NoError(t, err)
		if usage, ok := event.Payload.(agent.UsageUpdatePayload); ok {
			return usage
		}
	}
}

func waitForStatsRequests(t *testing.T, path string, want int) {
	t.Helper()
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		count := 0
		for line := range strings.SplitSeq(string(data), "\n") {
			if line == "get_session_stats" {
				count++
			}
		}
		return count >= want
	}, 3*time.Second, 10*time.Millisecond)
}

func statsRequestCount(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	count := 0
	for line := range strings.SplitSeq(string(data), "\n") {
		if line == "get_session_stats" {
			count++
		}
	}
	return count
}

func releaseUsagePeer(t *testing.T, fixture usageFixture) {
	t.Helper()
	require.NoError(t, os.WriteFile(fixture.holdPath, nil, 0o600))
}

func TestPiUsageReportsContextAndSessionTotalsSeparately(t *testing.T) {
	script := usagePeerScript{
		Stats: []usagePeerStats{
			{Data: json.RawMessage(`{"sessionId":"01-test","tokens":{"total":4219},"cost":0.00034169399999999997,"contextUsage":{"tokens":2124,"contextWindow":1048576,"percent":0.2025604248046875}}`)},
			{Data: json.RawMessage(`{"sessionId":"01-test","tokens":{"total":4300},"contextUsage":{"tokens":2200,"contextWindow":1048576}}`)},
		},
		PromptEvents: []json.RawMessage{
			json.RawMessage(`{"type":"agent_start"}`),
			json.RawMessage(`{"type":"turn_start"}`),
			json.RawMessage(`{"type":"turn_end","message":{"role":"assistant","content":[]},"toolResults":[]}`),
			json.RawMessage(`{"type":"turn_start"}`),
			json.RawMessage(`{"type":"turn_end","message":{"role":"assistant","content":[]},"toolResults":[]}`),
			json.RawMessage(`{"type":"agent_settled","aborted":false}`),
		},
	}
	f := newUsageFixture(t, script, false, false)

	initial := f.nextUsage(t)
	require.NotNil(t, initial.Context)
	require.NotNil(t, initial.Context.UsedTokens)
	assert.Equal(t, int64(2124), *initial.Context.UsedTokens)
	require.NotNil(t, initial.Context.WindowTokens)
	assert.Equal(t, int64(1048576), *initial.Context.WindowTokens)
	require.NotNil(t, initial.Context.UsedPercent)
	assert.InDelta(t, 0.2025604248046875, *initial.Context.UsedPercent, 0)
	require.NotNil(t, initial.Totals)
	require.NotNil(t, initial.Totals.TotalTokens)
	assert.Equal(t, int64(4219), *initial.Totals.TotalTokens)
	require.NotNil(t, initial.Totals.Cost)
	assert.Equal(t, "0.00034169399999999997", initial.Totals.Cost.Amount.String())
	assert.Equal(t, "USD", initial.Totals.Cost.Currency)
	assert.Equal(t, agent.UsageScopeSession, initial.Totals.Scope)
	assert.Equal(t, agent.UsageCoverageNative, initial.Totals.Coverage)
	assert.Nil(t, initial.Turn)

	receipt, err := f.session.StartOrSteer(f.ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "usage"}}}})
	require.NoError(t, err)
	assert.Equal(t, agent.InputAppliedNewWork, receipt.Result)
	settled := f.nextUsage(t)
	require.NotNil(t, settled.Context)
	assert.Equal(t, int64(2200), *settled.Context.UsedTokens)
	require.NotNil(t, settled.Totals)
	assert.Equal(t, int64(4300), *settled.Totals.TotalTokens)
	assert.Nil(t, settled.Totals.Cost)
	waitForStatsRequests(t, f.logPath, 2)
	require.Never(t, func() bool { return statsRequestCount(t, f.logPath) > 2 }, 150*time.Millisecond, 10*time.Millisecond)
}

func TestPiUsageReportsUnknownThenReplacesIt(t *testing.T) {
	script := usagePeerScript{
		Stats: []usagePeerStats{
			{Data: json.RawMessage(`{"sessionId":"01-test","tokens":{"total":4219},"contextUsage":null}`)},
			{Data: json.RawMessage(`{"sessionId":"01-test","tokens":{"total":5000},"contextUsage":{"tokens":2500,"contextWindow":1048576,"percent":0.238}}`)},
		},
		PromptEvents: []json.RawMessage{json.RawMessage(`{"type":"agent_settled","aborted":false}`)},
	}
	f := newUsageFixture(t, script, false, false)

	unknown := f.nextUsage(t)
	require.NotNil(t, unknown.Context)
	assert.Equal(t, agent.ContextUsageUnknown, unknown.Context.State)
	assert.Nil(t, unknown.Context.UsedTokens)
	assert.Nil(t, unknown.Context.WindowTokens)
	require.NotNil(t, unknown.Totals)
	assert.Equal(t, int64(4219), *unknown.Totals.TotalTokens)

	_, err := f.session.StartOrSteer(f.ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "settle"}}}})
	require.NoError(t, err)
	available := f.nextUsage(t)
	require.NotNil(t, available.Context)
	assert.Equal(t, agent.ContextUsageAvailable, available.Context.State)
	assert.Equal(t, int64(2500), *available.Context.UsedTokens)
	assert.Equal(t, int64(1048576), *available.Context.WindowTokens)
}

func TestPiUsageCompactionNullStaysUnknown(t *testing.T) {
	script := usagePeerScript{
		Stats: []usagePeerStats{
			{Data: json.RawMessage(`{"sessionId":"01-test","tokens":{"total":4219},"contextUsage":{"tokens":2124,"contextWindow":1048576}}`)},
			{Data: json.RawMessage(`{"sessionId":"01-test","tokens":{"total":5000},"cost":0.004,"contextUsage":{"tokens":null,"contextWindow":1048576,"percent":null}}`)},
		},
		PromptEvents: []json.RawMessage{
			json.RawMessage(`{"type":"compaction_end","reason":"threshold","result":{"summary":"summary","firstKeptEntryId":"x","tokensBefore":8000},"aborted":false,"willRetry":false}`),
		},
	}
	f := newUsageFixture(t, script, false, false)
	initial := f.nextUsage(t)
	assert.Equal(t, int64(2124), *initial.Context.UsedTokens)

	_, err := f.session.StartOrSteer(f.ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "compact"}}}})
	require.NoError(t, err)
	for {
		usage := f.nextUsage(t)
		if usage.Totals == nil {
			continue
		}
		require.NotNil(t, usage.Context)
		assert.Equal(t, agent.ContextUsageUnknown, usage.Context.State)
		assert.Nil(t, usage.Context.UsedTokens)
		assert.Nil(t, usage.Context.WindowTokens)
		assert.Nil(t, usage.Context.UsedPercent)
		require.NotNil(t, usage.Totals.TotalTokens)
		assert.Equal(t, int64(5000), *usage.Totals.TotalTokens)
		require.NotNil(t, usage.Totals.Cost)
		assert.Equal(t, "0.004", usage.Totals.Cost.Amount.String())
		break
	}
}

func TestPiUsageInvalidatesContextAndDropsLateSamples(t *testing.T) {
	script := usagePeerScript{
		Stats: []usagePeerStats{
			{Data: json.RawMessage(`{"sessionId":"01-test","tokens":{"total":4219},"contextUsage":{"tokens":2124,"contextWindow":1048576}}`)},
			{Hold: true, Data: json.RawMessage(`{"sessionId":"01-test","tokens":{"total":6000},"contextUsage":{"tokens":3000,"contextWindow":1048576}}`)},
			{Data: json.RawMessage(`{"sessionId":"01-test","tokens":{"total":7000},"contextUsage":{"tokens":3500,"contextWindow":1048576}}`)},
		},
		PromptEvents: []json.RawMessage{
			json.RawMessage(`{"type":"compaction_end","reason":"threshold","result":{"summary":"summary","firstKeptEntryId":"x","tokensBefore":8000},"aborted":false,"willRetry":false}`),
		},
	}
	f := newUsageFixture(t, script, false, false)
	initial := f.nextUsage(t)
	assert.Equal(t, int64(2124), *initial.Context.UsedTokens)

	_, err := f.session.StartOrSteer(f.ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "compact"}}}})
	require.NoError(t, err)
	unknown := f.nextUsage(t)
	require.NotNil(t, unknown.Context)
	assert.Equal(t, agent.ContextUsageUnknown, unknown.Context.State)
	waitForStatsRequests(t, f.logPath, 2)

	controller, ok := f.session.(agent.ConfigController)
	require.True(t, ok)
	_, err = controller.SetConfig(f.ctx, agent.ConfigChange{ID: agent.ConfigModel, Value: "another-model"})
	require.NoError(t, err)
	modelUnknown := f.nextUsage(t)
	assert.Equal(t, agent.ContextUsageUnknown, modelUnknown.Context.State)

	releaseUsagePeer(t, f)
	available := f.nextUsage(t)
	require.NotNil(t, available.Context)
	assert.Equal(t, agent.ContextUsageAvailable, available.Context.State)
	assert.Equal(t, int64(3500), *available.Context.UsedTokens)
	require.NotNil(t, available.Totals)
	assert.Equal(t, int64(7000), *available.Totals.TotalTokens)
	waitForStatsRequests(t, f.logPath, 3)
	require.Never(t, func() bool { return statsRequestCount(t, f.logPath) > 3 }, 100*time.Millisecond, 10*time.Millisecond)
}

func TestPiUsageSamplingFailureDoesNotEndSession(t *testing.T) {
	script := usagePeerScript{
		Stats: []usagePeerStats{
			{Error: "stats unavailable"},
			{Data: json.RawMessage(`{"sessionId":"01-test","tokens":{"total":5000},"contextUsage":{"tokens":2500,"contextWindow":1048576}}`)},
		},
		PromptEvents: []json.RawMessage{json.RawMessage(`{"type":"agent_settled","aborted":false}`)},
	}
	f := newUsageFixture(t, script, false, false)
	receipt, err := f.session.StartOrSteer(f.ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "retry"}}}})
	require.NoError(t, err)
	assert.Equal(t, agent.InputAppliedNewWork, receipt.Result)
	usage := f.nextUsage(t)
	require.NotNil(t, usage.Context)
	assert.Equal(t, agent.ContextUsageAvailable, usage.Context.State)
	assert.Equal(t, int64(2500), *usage.Context.UsedTokens)
	require.NotNil(t, usage.Totals)
	assert.Equal(t, int64(5000), *usage.Totals.TotalTokens)
}

func TestPiUsageIdentityMismatchDoesNotEndSession(t *testing.T) {
	script := usagePeerScript{
		Stats: []usagePeerStats{
			{Data: json.RawMessage(`{"sessionId":"01-test","tokens":{"total":4219},"contextUsage":{"tokens":2124,"contextWindow":1048576}}`)},
			{Data: json.RawMessage(`{"sessionId":"another-session","tokens":{"total":6000},"contextUsage":{"tokens":3000,"contextWindow":1048576}}`)},
			{Data: json.RawMessage(`{"sessionId":"01-test","tokens":{"total":7000},"contextUsage":{"tokens":3500,"contextWindow":1048576}}`)},
		},
		PromptEvents: []json.RawMessage{json.RawMessage(`{"type":"agent_settled","aborted":false}`)},
	}
	f := newUsageFixture(t, script, false, false)
	f.nextUsage(t)

	_, err := f.session.StartOrSteer(f.ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "first"}}}})
	require.NoError(t, err)
	waitForStatsRequests(t, f.logPath, 2)
	_, err = f.session.StartOrSteer(f.ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "second"}}}})
	require.NoError(t, err)
	waitForStatsRequests(t, f.logPath, 3)
	available := f.nextUsage(t)
	require.NotNil(t, available.Context)
	assert.Equal(t, int64(3500), *available.Context.UsedTokens)
	require.NotNil(t, available.Totals)
	assert.Equal(t, int64(7000), *available.Totals.TotalTokens)
}

func TestPiUsageResumeSamplesImmediately(t *testing.T) {
	script := usagePeerScript{Stats: []usagePeerStats{
		{Data: json.RawMessage(`{"sessionId":"01-test","tokens":{"total":4219},"contextUsage":{"tokens":2124,"contextWindow":1048576}}`)},
	}}
	f := newUsageFixture(t, script, true, false)
	usage := f.nextUsage(t)
	assert.Equal(t, int64(2124), *usage.Context.UsedTokens)
	assert.Equal(t, int64(4219), *usage.Totals.TotalTokens)
}

func TestPiUsageSamplingCanStayDisabled(t *testing.T) {
	script := usagePeerScript{PromptEvents: []json.RawMessage{
		json.RawMessage(`{"type":"agent_start"}`),
		json.RawMessage(`{"type":"agent_settled","aborted":false}`),
	}}
	f := newUsageFixture(t, script, false, true)
	_, err := f.session.StartOrSteer(f.ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "settle"}}}})
	require.NoError(t, err)
	for {
		event, err := f.stream.Next(f.ctx)
		require.NoError(t, err)
		if state, ok := event.Payload.(agent.StateUpdatePayload); ok && state.State != nil && *state.State == agent.StateIdle {
			break
		}
		_, isUsage := event.Payload.(agent.UsageUpdatePayload)
		require.False(t, isUsage)
	}
	require.Never(t, func() bool { return statsRequestCount(t, f.logPath) != 0 }, 100*time.Millisecond, 10*time.Millisecond)
}
