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
	s, err := p.resume(ctx, options, Permissions{}, &h)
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

const historyLimit = 10000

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
	before, err := h.page(ctx, 0, historyLimit)
	if err != nil {
		return err
	}
	if len(before.Messages) == historyLimit {
		tail, err := h.page(ctx, historyLimit, 1)
		if err != nil {
			return err
		}
		if !sameHistoryPage(before.Coverage, nil, tail) {
			return errors.New("claude: retained history exceeded its bound or changed before resume")
		}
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

func (h *replayAttachment) page(ctx context.Context, offset, limit int) (claude.SessionMessagesPage, error) {
	t := h.target
	page, err := claude.GetSessionMessages(ctx, t.sessionID, claude.SessionMessagesOptions{
		Scope:  claude.SessionQueryScope{ConfigDir: t.configDir, ProjectDir: t.cwd},
		Offset: offset, Limit: limit, MaxMessages: historyLimit,
	})
	h.queries++
	if err != nil {
		return page, err
	}
	c := page.Coverage
	if c.Status != "complete" || c.Atomic || c.ConfigDir != t.configDir || c.ProjectDir != t.cwd || c.SessionID != t.sessionID || c.Path != t.path {
		return page, errors.New("claude: retained history source mismatch")
	}
	info, path, err := regularTranscriptInfo(t.configDir, c.Path)
	if err != nil || path != t.canonicalPath || !os.SameFile(t.info, info) {
		return page, errors.New("claude: retained transcript file changed")
	}
	for _, m := range page.Messages {
		if err := ctx.Err(); err != nil {
			return page, err
		}
		var record map[string]json.RawMessage
		if m.SessionID != t.sessionID || m.UUID == "" || json.Unmarshal(m.Raw, &record) != nil {
			return page, errors.New("claude: invalid retained record identity")
		}
		if raw, present := record["cwd"]; present {
			cwd, ok := visibleString(raw)
			if !ok || !filepath.IsAbs(cwd) || !sameDirectory(cwd, t.cwd) {
				return page, errors.New("claude: retained record project mismatch")
			}
		}
	}
	return page, nil
}

func (h *replayAttachment) read(ctx context.Context, consume historyreader.Consume) (agent.ReplayCompletedPayload, error) {
	var result agent.ReplayCompletedPayload
	baseline, err := h.page(ctx, 0, historyLimit)
	if err != nil {
		return result, err
	}
	if orderedDigest(baseline.Messages) != h.before {
		return result, errors.New("claude: retained history changed during resume")
	}

	tools := make(retainedTools)
	const pageSize = 100
	for offset := 0; ; offset += pageSize {
		page, err := h.page(ctx, offset, pageSize)
		if err != nil {
			return result, err
		}
		end := min(offset+pageSize, len(baseline.Messages))
		if offset > end || !sameHistoryPage(baseline.Coverage, baseline.Messages[offset:end], page) {
			return result, errors.New("claude: retained history exceeded its bound or changed across pages")
		}
		emit := func(ctx context.Context, r historyreader.Record) error {
			r.Meta["pagination"] = map[string]any{"offset": offset, "limit": pageSize, "scan": "full_file_per_call"}
			r.Meta["query"] = h.evidence(page.Coverage)
			return consume(ctx, r)
		}
		for _, message := range page.Messages {
			if err := tools.deliver(ctx, message, emit); err != nil {
				return result, err
			}
		}
		if len(page.Messages) < pageSize {
			break
		}
	}

	final, err := h.page(ctx, 0, historyLimit)
	if err != nil {
		return result, err
	}
	if !sameHistoryPage(baseline.Coverage, baseline.Messages, final) {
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

func sameHistoryPage(coverage claude.SessionMessagesCoverage, expected []claude.SessionMessage, actual claude.SessionMessagesPage) bool {
	coverage.Limits.Offset = actual.Coverage.Limits.Offset
	coverage.Limits.Limit = actual.Coverage.Limits.Limit
	if coverage != actual.Coverage || len(expected) != len(actual.Messages) {
		return false
	}
	for i, message := range expected {
		if !bytes.Equal(message.Raw, actual.Messages[i].Raw) {
			return false
		}
	}
	return true
}
