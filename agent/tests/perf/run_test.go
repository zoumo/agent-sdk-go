//go:build darwin || linux

package perf_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	ag "github.com/zoumo/agent-sdk-go/agent/antigravity"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
	"github.com/zoumo/agent-sdk-go/agent/pi"
	claudetypes "github.com/zoumo/agent-sdk-go/client/claude/types"
	"github.com/zoumo/agent-sdk-go/client/codex"
	load "github.com/zoumo/agent-sdk-go/internal/testsupport/sessionload"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("2.1.341 (Claude Code)")
		return
	}
	if config := os.Getenv("SESSION_PEER"); config != "" {
		if err := load.Serve(config); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

type lane struct {
	load.Plan
	n       int
	submit  func(context.Context, string) (agent.InputReceipt, error)
	close   func(context.Context) error
	x       record
	done    chan struct{}
	mu      sync.Mutex
	pending map[string]int64
	preview string
}

func newLane(p load.Plan, n int) *lane {
	return &lane{Plan: p, n: n, x: record{ID: p.ID(n), Calls: make([]call, 0, p.Count(p.Input)), Reads: make([]read, 0, p.Count(p.Output))}, pending: map[string]int64{}, done: make(chan struct{})}
}

// The matrix builder installs the same admission tap in both test binaries.
// Plain go test needs neither instrumentation nor production changes.
func install(_ func(agent.Event)) { panic("build with matrix.py") }

func (l *lane) publish(e agent.Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pending[e.EventID] = load.Tick()
	l.x.Peak = max(l.x.Peak, len(l.pending))
}

func (l *lane) fail(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.x.Errors) < 8 {
		l.x.Errors = append(l.x.Errors, s)
	}
}

func (l *lane) consume(e agent.Event, at int64) {
	if e.SessionID != l.x.ID {
		l.fail("foreign session")
		return
	}
	l.mu.Lock()
	published, ok := l.pending[e.EventID]
	delete(l.pending, e.EventID)
	l.mu.Unlock()
	if !ok {
		l.fail("publication missing")
	}
	var content []agent.ContentBlock
	fact := false
	switch v := e.Payload.(type) {
	case agent.MessageChunk:
		content = v.Content
	case agent.ToolResultPayload:
		fact = true
		if v.Status != "completed" {
			l.fail("status")
		}
		content = v.Content
		if l.Provider == "pi" {
			if v.RawOutput == nil {
				l.fail("missing raw result")
				return
			}
			raw, err := json.Marshal(*v.RawOutput)
			var data struct{ Content []agent.ContentBlock }
			if err != nil || json.Unmarshal(raw, &data) != nil {
				l.fail("raw result")
				return
			}
			content = data.Content
		} else if l.Provider == "codex" && v.RawOutput != nil {
			if text, ok := (*v.RawOutput).(string); ok {
				content = blocks(text)
			}
		}
	case agent.SessionErrorPayload:
		l.fail(v.Reason + " " + v.Message)
		return
	case agent.AgentMessage:
		l.fail("unexpected complete message")
		return
	default:
		return
	}
	if len(content) != 1 || content[0].Text == nil {
		l.fail("text")
		return
	}
	text := content[0].Text.Text
	observed := at
	if !l.Native() {
		observed = load.Tick()
	}
	i := len(l.x.Reads)
	if !fact {
		k := l.x.Previews
		if k/4 != i {
			l.fail("preview order")
		}
		if l.Native() {
			if k%4 == 0 {
				l.preview = l.Body(l.n, "f", i, 0)
			}
			expected := l.preview
			if text != expected[k%4*2048:(k%4+1)*2048] {
				l.fail("preview mismatch")
			}
		} else if _, err := l.Verify(text, l.n, "p", k); err != nil {
			l.fail(err.Error())
		}
		l.x.Previews++
		return
	}
	if l.x.Previews != 4*(i+1) {
		l.fail("fact order")
	}
	if l.Native() && e.Payload.(agent.ToolResultPayload).ToolCallID != l.Item(l.n, i) {
		l.fail("tool call order: " + e.Payload.(agent.ToolResultPayload).ToolCallID)
	}
	stamp, err := l.Verify(text, l.n, "f", i)
	if err != nil {
		l.fail(err.Error())
		return
	}
	l.x.Reads = append(l.x.Reads, read{published, at, observed, load.Tick(), stamp})
	if len(l.x.Reads) == l.Count(l.Output) {
		close(l.done)
	}
}

func blocks(text string) []agent.ContentBlock {
	return []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: text}}}
}

func (l *lane) send(ctx context.Context, text string, first bool) error {
	start := load.Tick()
	r, err := l.submit(ctx, text)
	end := load.Tick()
	if err != nil {
		return fmt.Errorf("submit: %w", err)
	}
	a := r.Acceptance
	if a.Sent == nil || !*a.Sent || r.Result == agent.InputNotApplied {
		return fmt.Errorf("unsent receipt %s", r.Result)
	}
	if l.Native() {
		want := agent.InputAppliedBestEffort
		if l.Provider == "codex" {
			want = agent.InputAppliedCurrentWork
			if first {
				want = agent.InputAppliedNewWork
			}
			if a.NativeAccepted == nil || !*a.NativeAccepted {
				return errors.New("native acceptance")
			}
		} else if a.NativeAccepted != nil {
			return errors.New("unexpected native acceptance")
		}
		if r.Result != want || r.Submission == "" || a.NativeRecorded != nil {
			return fmt.Errorf("receipt %s, expected %s", r.Result, want)
		}
	}
	if !first {
		l.x.Calls = append(l.x.Calls, call{start, end, r.Submission})
	}
	return nil
}

func (l *lane) work(ctx context.Context, epoch int64) error {
	if err := l.send(ctx, strconv.FormatInt(epoch, 10), true); err != nil {
		return err
	}
	if load.Tick() >= epoch {
		l.fail("late start")
	}
	for i := range l.Count(l.Input) {
		load.Wait(l.Slot(epoch, i, l.Input))
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := l.send(ctx, l.Body(l.n, "i", i, 0), false); err != nil {
			return err
		}
	}
	select {
	case <-l.done:
	case <-ctx.Done():
		return errors.New("drain timeout")
	}
	for {
		if _, err := os.Stat(l.Path(l.n)); err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return errors.New("journal missing")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func startSDK(t *testing.T, ctx context.Context, r trial, lanes []*lane, readers *sync.WaitGroup) func() error {
	p := r.Plan
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	env := []string{"GOMAXPROCS=15", "HOME=" + p.Dir, "GORACE=atexit_sleep_ms=0"}
	var core agent.Core
	switch p.Provider {
	case "codex":
		core = agentcodex.New(agentcodex.Config{
			Launch: &agentcodex.LaunchOptions{Executable: exe, Dir: p.Dir, Env: processenv.Complete(append(env, "SESSION_PEER="+p.Env(0)))},
			Limits: codex.Limits{Subscriptions: r.Subscriptions},
		})
	case "claude":
		core = agentclaude.New(agentclaude.Config{
			Launch:                 &agentclaude.LaunchOptions{Executable: exe, Env: processenv.Complete(env)},
			DisableContextSampling: true,
			Initialize:             &claudetypes.InitializeOptions{ForwardSubagentText: new(false)},
		})
	case "pi":
		core = agentpi.New(agentpi.Config{Launch: &agentpi.LaunchOptions{Executable: exe}})
	case "antigravity":
		core = ag.New(ag.Config{Launch: &ag.LaunchOptions{Executable: exe}})
	default:
		t.Fatal("unknown adapter")
	}
	_, err = core.Start(ctx)
	require.NoError(t, err)
	for _, l := range lanes {
		cwd := filepath.Join(p.Dir, l.x.ID)
		require.NoError(t, os.Mkdir(cwd, 0o700))
		opts := agent.OpenOptions{Cwd: cwd}
		if p.Provider != "codex" {
			opts.ProcessEnv = map[string]string{"SESSION_PEER": p.Env(l.n), "PI_CODING_AGENT_SESSION_DIR": cwd, "GOMAXPROCS": "15"}
		}
		s, openErr := core.Open(ctx, opts)
		require.NoError(t, openErr)
		require.Equal(t, l.x.ID, s.ID())
		stream, streamErr := s.Events()
		require.NoError(t, streamErr)
		l.submit = func(ctx context.Context, text string) (agent.InputReceipt, error) {
			return s.StartOrSteer(ctx, agent.Input{Content: blocks(text)})
		}
		l.close = s.Close
		readers.Go(func() {
			for {
				e, err := stream.Next(ctx)
				at := load.Tick()
				if err != nil {
					l.x.EOF = errors.Is(err, io.EOF)
					if !l.x.EOF {
						l.fail("stream: " + err.Error())
					}
					return
				}
				l.consume(e, at)
			}
		})
	}
	return func() error { return core.Stop(ctx) }
}

type trial struct {
	load.Plan
	Mode          string
	Subscriptions int `json:",omitempty"`
	Epoch         int64
	Results       []result
	Errors        []string
}

func save(t *testing.T, path string, x any) {
	t.Helper()
	b, err := json.Marshal(x)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, b, 0o600))
}

func TestMatrix(t *testing.T) {
	config := os.Getenv("SESSION_MATRIX")
	if config == "" {
		t.Skip("opt in with matrix.py")
	}
	var r trial
	require.NoError(t, json.Unmarshal([]byte(config), &r))
	p := r.Plan
	ctx, cancel := context.WithTimeout(t.Context(), time.Duration(p.Warm+p.Hold+32)*time.Second)
	defer cancel()
	var readers, workers sync.WaitGroup
	lanes := make([]*lane, p.Sessions)
	byID := map[string]*lane{}
	for i := range lanes {
		lanes[i] = newLane(p, i+1)
		byID[lanes[i].x.ID] = lanes[i]
	}
	start := runtime.NumGoroutine()
	var stop func() error
	if r.Mode == "sdk" {
		install(func(e agent.Event) {
			if l := byID[e.SessionID]; l != nil {
				l.publish(e)
			}
		})
		stop = startSDK(t, ctx, r, lanes, &readers)
	} else {
		stop = startForwarder(t, ctx, p, lanes, &readers, r.Mode)
	}
	r.Epoch = load.Tick() + 1e9
	save(t, filepath.Join(p.Dir, "start.json"), map[string]int64{"epoch": r.Epoch, "wall": time.Now().UnixNano() + r.Epoch - load.Tick()})
	run, end := context.WithTimeout(ctx, time.Duration(p.Warm+p.Hold+4)*time.Second)
	defer end()
	for _, l := range lanes {
		workers.Go(func() {
			if err := l.work(run, r.Epoch); err != nil {
				l.fail(err.Error())
			}
			if err := l.close(ctx); err != nil {
				l.fail("close: " + err.Error())
			}
		})
	}
	workers.Wait()
	if err := stop(); err != nil {
		r.Errors = append(r.Errors, err.Error())
	}
	readers.Wait()
	for _, l := range lanes {
		l.mu.Lock()
		l.x.Pending = len(l.pending)
		l.mu.Unlock()
		var j load.Journal
		b, err := os.ReadFile(p.Path(l.n))
		if err != nil || json.Unmarshal(b, &j) != nil {
			l.fail("journal missing")
		}
		save(t, filepath.Join(p.Dir, l.x.ID+".json"), l.x)
		row := measure(p, r.Epoch, l.x, j)
		if r.Mode == "drain" {
			row.Failures = l.x.Errors
			if !l.x.EOF || len(j.Facts) != p.Count(p.Output) {
				row.fail("drain_incomplete")
			}
			if len(j.Facts) == p.Count(p.Output) {
				var generation []int64
				for i := p.Warm * p.Output; i < len(j.Facts); i++ {
					generation = append(generation, j.Facts[i].Generated-p.Slot(r.Epoch, i, p.Output))
				}
				row.P99MS["generation"] = p99(generation)
			}
		}
		r.Results = append(r.Results, row)
	}
	for i := 0; i < 50 && runtime.NumGoroutine() > start; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if runtime.NumGoroutine() > start {
		buf := make([]byte, 1<<18)
		n := runtime.Stack(buf, true)
		r.Errors = append(r.Errors, "goroutine leak")
		t.Log(string(buf[:n]))
	}
	save(t, filepath.Join(p.Dir, "report.json"), r)
	require.Empty(t, r.Errors)
	for _, row := range r.Results {
		if len(row.Failures) > 0 {
			t.Errorf("%s: %s", row.ID, strings.Join(row.Failures, ", "))
		}
	}
}

func TestConsumerRejectsCorruptStream(t *testing.T) {
	for _, reason := range []string{"order", "foreign session", "body mismatch", "fact order"} {
		t.Run(reason, func(t *testing.T) {
			p := load.Plan{Provider: "pi", Input: 1, Output: 1, Hold: 12}
			l := newLane(p, 1)
			text := p.Body(1, "p", 0, 0)
			if reason == "order" {
				text = p.Body(1, "p", 1, 0)
			}
			if reason == "body mismatch" {
				text = text[:2047] + "x"
			}
			e := agent.Event{SessionID: l.x.ID, EventID: "event", Payload: agent.MessageChunk{Content: blocks(text)}}
			if reason == "foreign session" {
				e.SessionID = p.ID(2)
			}
			if reason == "fact order" {
				raw := any(obj{"content": []obj{{"type": "text", "text": p.Body(1, "f", 0, 1)}}})
				e.Payload = agent.ToolResultPayload{Status: "completed", RawOutput: &raw}
			}
			l.publish(e)
			l.consume(e, load.Tick())
			require.Contains(t, l.x.Errors, reason)
		})
	}
}

func TestRecompute(t *testing.T) {
	dir := os.Getenv("SESSION_RECOMPUTE")
	if dir == "" {
		t.Skip("set SESSION_RECOMPUTE to a recorded round")
	}
	var r trial
	b, err := os.ReadFile(filepath.Join(dir, "report.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(b, &r))
	require.NotEqual(t, "drain", r.Mode)
	require.Len(t, r.Results, r.Sessions)
	for i, row := range r.Results {
		var x record
		var j load.Journal
		name := filepath.Join(dir, r.ID(i+1))
		data, err := os.ReadFile(name + ".json")
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(data, &x))
		data, err = os.ReadFile(name + ".peer")
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(data, &j))
		actual := measure(r.Plan, r.Epoch, x, j)
		require.ElementsMatch(t, row.Failures, actual.Failures)
		row.Failures = nil
		actual.Failures = nil
		require.Equal(t, row, actual)
	}
}
