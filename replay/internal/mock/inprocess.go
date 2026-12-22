package mock

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
	"github.com/zoumo/agent-sdk-go/replay/internal/history"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
	"github.com/zoumo/agent-sdk-go/replay/internal/protocol/recording"
	"github.com/zoumo/agent-sdk-go/replay/internal/protocol/replay"
	"github.com/zoumo/agent-sdk-go/replay/internal/version"
)

// InProcessStreams are the fixture-side endpoints transferred to one run.
type InProcessStreams struct {
	Reader io.ReadCloser
	Writer io.WriteCloser
	Stderr io.Writer
}

// InProcessCallbacks connect replay progress and caller-owned cleanup to the
// public run handle.
type InProcessCallbacks struct {
	Started         func(lifecycle.MockContext) error
	FullConsumption func()
	CloseStreams    func(error) error
}

type inProcessReplayPolicy struct {
	prepared  Prepared
	streams   InProcessStreams
	callbacks InProcessCallbacks
}

// RunInProcess reuses the normal mock execution transaction with a replay
// policy backed by caller-owned closeable streams.
func RunInProcess(ctx context.Context, prepared Prepared, streams InProcessStreams, callbacks InProcessCallbacks) (*Result, error) {
	if streams.Reader == nil || streams.Writer == nil || streams.Stderr == nil {
		return nil, errors.New("in-process mock requires reader, writer and stderr streams")
	}
	if callbacks.CloseStreams == nil {
		return nil, errors.New("in-process mock requires stream cleanup")
	}
	return lifecycle.RunMock(ctx, lifecycle.MockRequest{
		FixtureDir:  prepared.FixtureDir,
		Connection:  prepared.Connection,
		ExecutionID: prepared.ExecutionID,
		NativeArgs:  prepared.NativeArgs,
		Timeout:     prepared.Timeout,
		ProgressFD:  -1,
		ResultFD:    -1,
		Artifact:    prepared.Artifact,
		RequireNew:  prepared.ExecutionID == "",
	}, inProcessReplayPolicy{
		prepared:  prepared,
		streams:   streams,
		callbacks: callbacks,
	})
}

func (p inProcessReplayPolicy) Started(_ context.Context, run lifecycle.MockContext) error {
	if p.callbacks.Started == nil {
		return nil
	}
	return p.callbacks.Started(run)
}

func (p inProcessReplayPolicy) Replay(ctx context.Context, run lifecycle.MockContext) error {
	return replayInProcessConnection(ctx, p, run)
}

func replayInProcessConnection(ctx context.Context, policy inProcessReplayPolicy, run lifecycle.MockContext) (err error) {
	reportPath := run.ConnectionReceipt()
	outcome, openErr := openReplayOutcome(reportPath, tool.Object{
		"schemaVersion":   2,
		"materialId":      run.Artifact().ID,
		"executionId":     run.Execution().ExecutionID,
		"connectionId":    run.Connection(),
		"version":         1,
		"status":          "failed",
		"peer":            "Go in-process mock",
		"transport":       lifecycle.MockTransportInProcess,
		"nativeLaunched":  false,
		"fullConsumption": false,
		"clientEOF":       false,
		"cleanupComplete": true,
		"recording":       run.MaterialReference(),
		"toolVersion":     version.String(),
	})
	if openErr != nil {
		closeErr := policy.callbacks.CloseStreams(openErr)
		return lifecycle.ClassifyFailure(lifecycle.FailureClassCleanup, errors.Join(openErr, closeErr))
	}
	defer func() {
		err = errors.Join(err, outcome.finish(lifecycle.ContextFailure(ctx), policy.callbacks.CloseStreams))
	}()

	manifest, document, loadErr := loadMockPhase(run.Artifact().Path, policy.prepared.Agent, run.Connection())
	if loadErr != nil {
		outcome.recordReplay(false, lifecycle.ClassifyFailure(lifecycle.FailureClassInternal, loadErr))
		return nil
	}
	outcome.receipt["provider"] = policy.prepared.Agent
	outcome.bind(manifest, document)
	projection, err := claudeResumeProjection(run, document)
	if err != nil {
		outcome.recordReplay(false, lifecycle.ClassifyFailure(lifecycle.FailureClassInternal, err))
		return nil
	}
	replayCtx, cancel := context.WithTimeout(ctx, replayTimeout(policy.prepared.Agent, policy.prepared.Timeout, document.Timeout))
	defer cancel()
	closed := make(chan struct{})
	stop := context.AfterFunc(replayCtx, func() {
		_ = policy.callbacks.CloseStreams(lifecycle.ContextFailure(replayCtx))
		close(closed)
	})
	defer func() {
		if !stop() {
			<-closed
		}
	}()
	consumed := false
	replayErr := replay.RunStreams(
		replayCtx,
		document,
		recording.Limits{},
		"",
		&classifiedReader{ReadCloser: policy.streams.Reader},
		&classifiedWriter{WriteCloser: policy.streams.Writer},
		func() error {
			consumed = true
			if policy.callbacks.FullConsumption != nil {
				policy.callbacks.FullConsumption()
			}
			return nil
		}, projection,
	)
	outcome.recordReplay(consumed, replayErr)
	outcome.recordHistory(history.Check(run.OverlayRoot(), run.Execution().HistoryFiles))
	return nil
}

func claudeResumeProjection(run lifecycle.MockContext, document *recording.Document) (*replay.ClaudeResumeProjection, error) {
	if run.Fixture().AgentType != "claude" {
		return nil, nil
	}
	root := run.Artifact().Path
	var plan tool.Object
	if err := tool.ReadJSON(filepath.Join(root, "plan.json"), &plan); err != nil {
		return nil, err
	}
	if run.Connection() == "main" && plan["provider"] == "claude" && plan["driverProfile"] == "execution-failure" {
		// The spare starts before the session claims its working directory.
		// Bind the recorded claim to the independent native init frame.
		for _, frame := range document.Frames {
			kind, _ := frame.Wire.Member("type")
			subtype, _ := frame.Wire.Member("subtype")
			name, _ := kind.String()
			event, _ := subtype.String()
			if name == "system" && event == "init" {
				cwd, _ := frame.Wire.Member("cwd")
				recorded, _ := cwd.String()
				return &replay.ClaudeResumeProjection{
					RecordedCWD: recorded,
					Workspace:   filepath.Join(lifecycle.TemplateRoot(run.FixtureDir(), "mock"), "workspace"),
					Claim:       true,
				}, nil
			}
		}
		return nil, errors.New("claude: missing native init for claimed workspace")
	}
	if run.Connection() != "probe" || !corpus.ClaudeAdmissionResume(plan) {
		return nil, nil
	}
	args, err := corpus.ClaudeAdmissionArgs(root, plan, true)
	if err != nil {
		return nil, err
	}
	id := ""
	for _, arg := range args {
		if value, ok := strings.CutPrefix(arg, "--resume="); ok {
			if value == "" || id != "" {
				return nil, errors.New("claude: resume projection has ambiguous sealed native session")
			}
			id = value
		}
	}
	if id == "" {
		return nil, errors.New("claude: resume projection has no sealed native session")
	}
	var manifest tool.Object
	if err := tool.ReadJSON(filepath.Join(root, "remote-probe", "raw", "manifest.json"), &manifest); err != nil {
		return nil, err
	}
	return &replay.ClaudeResumeProjection{
		RecordedCWD: tool.Str(tool.Obj(manifest["native"])["cwd"]),
		Workspace:   run.Execution().Workspace,
		SessionID:   id,
	}, nil
}

type classifiedReader struct {
	io.ReadCloser
}

func (r *classifiedReader) Read(value []byte) (int, error) {
	n, err := r.ReadCloser.Read(value)
	if err != nil && !errors.Is(err, io.EOF) {
		err = lifecycle.ClassifyFailure(lifecycle.FailureClassTransport, err)
	}
	return n, err
}

type classifiedWriter struct {
	io.WriteCloser
}

func (w *classifiedWriter) Write(value []byte) (int, error) {
	n, err := w.WriteCloser.Write(value)
	if err == nil && n != len(value) {
		err = io.ErrShortWrite
	}
	if err != nil {
		err = lifecycle.ClassifyFailure(lifecycle.FailureClassTransport, err)
	}
	return n, err
}
