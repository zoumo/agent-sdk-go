package agentclaude

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/historyreader"
	"github.com/zoumo/agent-sdk-go/client/claude"
)

var _ agent.ReplayCore = (*Core)(nil)

// ResumeWithReplay attaches to the saved main session and delivers its retained
// content before live events in the same stream.
func (p *Core) ResumeWithReplay(ctx context.Context, options agent.ResumeOptions) (agent.ReplaySession, error) {
	if options.PermissionPreset == "" {
		options.PermissionPreset = agent.DefaultPermissionPreset
	}
	var h replayAttachment
	s, err := p.resume(ctx, options, Permissions{}, nil, &h)
	if err != nil {
		return nil, err
	}
	return &replaySession{s}, nil
}

type replaySession struct{ *session }

func (s *replaySession) ReplaySource() agent.HistorySource { return s.stream.ReplaySource() }

// HistorySource is the native evidence in ReplaySession.ReplaySource().Native.
type HistorySource struct {
	ID        string `json:"id"`
	Cwd       string `json:"cwd"`
	ConfigDir string `json:"configDir"`
	Path      string `json:"path"`
}

const (
	historyLimit              = 10000
	historyDriftCheckInterval = 100
)

type replayAttachment struct {
	target  *resumeTarget
	source  agent.HistorySource
	before  [sha256.Size]byte
	queries int
}

// Use the selected storage tree for both the native process and the query.
// The last process environment value wins, including a per-session override.
func replayEnvironment(env []string, configDir string) ([]string, error) {
	for _, entry := range slices.Backward(env) {
		name, value, _ := strings.Cut(entry, "=")
		if name == "CLAUDE_CONFIG_DIR" || runtime.GOOS == "windows" && strings.EqualFold(name, "CLAUDE_CONFIG_DIR") {
			if !filepath.IsAbs(value) || !sameDirectory(value, configDir) {
				return nil, errors.New("claude: history and process configuration directories differ")
			}
			return env, nil
		}
	}
	return append(env, "CLAUDE_CONFIG_DIR="+configDir), nil
}

func (h *replayAttachment) prepare(ctx context.Context, target *resumeTarget) error {
	h.target = target
	before, _, err := h.scan(ctx, nil)
	if err != nil {
		return err
	}
	h.before = orderedDigest(before.Messages)
	evidence, err := json.Marshal(HistorySource{ID: target.sessionID, Cwd: target.cwd, ConfigDir: target.configDir, Path: target.path})
	if err != nil {
		return err
	}
	h.source = agent.HistorySource{SessionID: target.sessionID, Scope: agent.HistoryMainSession, Native: evidence}
	return nil
}

// Each raw record is one JSONL line. Its bytes include the UUID and every
// native field. The newline separates records unambiguously.
func orderedDigest(messages []claude.SessionMessage) [sha256.Size]byte {
	sum := sha256.New()
	for _, m := range messages {
		sum.Write(m.Raw)
		sum.Write([]byte{'\n'})
	}
	return [sha256.Size]byte(sum.Sum(nil))
}

func (h *replayAttachment) bind(s *session) {
	s.stream.EnableReplay(h.source, historyreader.Events(s.ID(), h.read))
}

func (h *replayAttachment) scan(ctx context.Context, expected os.FileInfo) (claude.SessionMessagesPage, os.FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return claude.SessionMessagesPage{}, nil, err
	}
	before, err := h.checkTranscript(expected)
	if err != nil {
		return claude.SessionMessagesPage{}, nil, err
	}
	t := h.target
	// Request one extra message so the bounded query detects overflow in this scan.
	page, err := claude.GetSessionMessages(ctx, t.sessionID, claude.SessionMessagesOptions{
		Scope:       claude.SessionQueryScope{ConfigDir: t.configDir, ProjectDir: t.cwd},
		Limit:       historyLimit + 1,
		MaxMessages: historyLimit + 1,
	})
	h.queries++
	if err != nil {
		return page, nil, err
	}
	c := page.Coverage
	if c.Status != "complete" || c.Atomic || c.ConfigDir != t.configDir || c.ProjectDir != t.cwd || c.SessionID != t.sessionID || c.Path != t.path {
		return page, nil, errors.New("claude: retained history source mismatch")
	}
	if len(page.Messages) > historyLimit {
		return page, nil, errors.New("claude: retained history exceeded its bound")
	}
	for _, m := range page.Messages {
		if err := ctx.Err(); err != nil {
			return page, nil, err
		}
		var record map[string]json.RawMessage
		if m.SessionID != t.sessionID || m.UUID == "" || json.Unmarshal(m.Raw, &record) != nil {
			return page, nil, errors.New("claude: invalid retained record identity")
		}
		if raw, present := record["cwd"]; present {
			cwd, ok := visibleString(raw)
			if !ok || !filepath.IsAbs(cwd) || !sameDirectory(cwd, t.cwd) {
				return page, nil, errors.New("claude: retained record project mismatch")
			}
		}
	}
	after, err := h.checkTranscript(before)
	return page, after, err
}

func (h *replayAttachment) checkTranscript(expected os.FileInfo) (os.FileInfo, error) {
	t := h.target
	info, path, err := regularTranscriptInfo(t.configDir, t.path)
	if err != nil || path != t.canonicalPath || !os.SameFile(t.info, info) {
		return nil, errors.New("claude: retained transcript file changed")
	}
	if expected != nil && (info.Size() != expected.Size() || !info.ModTime().Equal(expected.ModTime())) {
		return nil, errors.New("claude: retained transcript size or modification time changed")
	}
	return info, nil
}

func (h *replayAttachment) read(ctx context.Context, consume historyreader.Consume) (agent.ReplayCompletedPayload, error) {
	var result agent.ReplayCompletedPayload
	baseline, baselineInfo, err := h.scan(ctx, nil)
	if err != nil {
		return result, err
	}
	if orderedDigest(baseline.Messages) != h.before {
		return result, errors.New("claude: retained history changed during resume")
	}

	emit := func(ctx context.Context, r historyreader.Record) error {
		r.Meta["query"] = h.evidence(baseline.Coverage)
		return consume(ctx, r)
	}
	tools := make(retainedTools)
	for i, message := range baseline.Messages {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if i > 0 && i%historyDriftCheckInterval == 0 {
			if _, err := h.checkTranscript(baselineInfo); err != nil {
				return result, err
			}
		}
		if err := tools.deliver(ctx, message, emit); err != nil {
			return result, err
		}
	}

	final, _, err := h.scan(ctx, baselineInfo)
	if err != nil {
		return result, err
	}
	if baseline.Coverage != final.Coverage ||
		!slices.EqualFunc(baseline.Messages, final.Messages, func(a, b claude.SessionMessage) bool {
			return bytes.Equal(a.Raw, b.Raw)
		}) {
		return result, errors.New("claude: retained history changed during delivery")
	}
	return agent.ReplayCompletedPayload{Verification: "ordered_raw_uuid_revalidation", Meta: h.evidence(final.Coverage)}, nil
}

func (h *replayAttachment) evidence(c claude.SessionMessagesCoverage) map[string]any {
	return map[string]any{
		"atomic": false, "queries": h.queries, "scan": "full_file_per_call",
		"coverage": map[string]any{
			"status": c.Status, "bytes": c.Bytes, "lines": c.Lines, "records": c.Records, "entries": c.Entries,
		},
	}
}
