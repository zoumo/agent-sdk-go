package agentclaude

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/internal/claudestorage"
	"github.com/zoumo/agent-sdk-go/processenv"
)

type resumeAttempt struct {
	target *resumeTarget
}

type resumeTarget struct {
	configDir     string
	sessionID     string
	cwd           string
	path          string
	canonicalPath string
	info          os.FileInfo
}

func (p *Core) prepareResume(
	ctx context.Context,
	options agent.ResumeOptions,
	env []string,
) (*resumeAttempt, error) {
	workDir, err := filepath.Abs(cmp.Or(p.config.Launch.Dir, options.Cwd))
	if err != nil {
		return nil, nativeOperationError("resume", err)
	}
	options.Cwd = workDir
	configDir, err := claudestorage.ResolveConfigDir(workDir, env)
	if err != nil {
		return nil, adapterError(
			agent.ErrorFailedPrecondition,
			ErrorReasonResumeConfigDirRequired,
			"cannot resolve Claude resume configuration directory from the process environment",
			err,
		)
	}
	if err := p.requireResumeVersion(ctx, workDir, env); err != nil {
		return nil, err
	}
	target, err := preflightResume(ctx, options, configDir)
	if err != nil {
		return nil, err
	}
	return &resumeAttempt{target: target}, nil
}

func (p *Core) requireResumeVersion(ctx context.Context, cwd string, env []string) error {
	cliPath := p.config.Launch.Executable
	if cliPath == "" {
		cliPath = "claude"
	}
	_, err := claude.CheckCLIVersion(ctx, claude.Options{CLIPath: cliPath, Args: p.config.Launch.Args, WorkDir: cwd, Env: processenv.Complete(env)})
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*processenv.ValidationError](err); ok {
		return nativeOperationError("resume", err)
	}
	var versionErr *claude.CLIVersionError
	if errors.As(err, &versionErr) {
		reason := ErrorReasonResumeVersionUnsupported
		if versionErr.Version == "" {
			reason = ErrorReasonResumeVersionUnconfirmed
		}
		return adapterError(
			agent.ErrorUnsupported,
			reason,
			"Claude resume requires stable CLI >= "+claude.MinimumCLIVersion,
			err,
		)
	}
	return adapterError(
		agent.ErrorUnavailable,
		ErrorReasonResumeVersionQueryFailed,
		"query Claude version before resume",
		err,
	)
}

func preflightResume(
	ctx context.Context,
	options agent.ResumeOptions,
	configDir string,
) (*resumeTarget, error) {
	source := HistorySource{ID: options.SessionID, Cwd: options.Cwd, ConfigDir: configDir}
	fail := func(reason, message string, cause error) error {
		return adapterError(agent.ErrorFailedPrecondition, reason, message, &ResumePreflightError{Source: source, Cause: cause})
	}
	result, err := queryResumeInfo(
		ctx,
		configDir,
		options.SessionID,
		options.Cwd,
	)
	if result.MissingPath != "" {
		source.Path = result.MissingPath
		cause := fail(
			ErrorReasonResumePreflightMissing,
			"Claude saved session was not found",
			err,
		)
		return nil, &agent.OpenFailure{Cause: cause, Released: true, RecoveryMaterialMissing: true}
	}
	if result.Info != nil {
		source.Path = result.Info.Path
	}
	if err != nil {
		return nil, fail(
			ErrorReasonResumePreflightQueryFailed,
			"Claude saved-session metadata could not be verified",
			err,
		)
	}
	if result.Info == nil || result.Coverage.Status != "complete" || result.Coverage.ConfigDir != configDir ||
		result.Coverage.ProjectDir != options.Cwd {
		return nil, fail(
			ErrorReasonResumePreflightIncomplete,
			"Claude saved-session metadata coverage is incomplete",
			nil,
		)
	}
	info := result.Info
	if info.SessionID != options.SessionID {
		return nil, fail(
			ErrorReasonResumePreflightIdentityMismatch,
			"Claude saved-session identity does not match the requested session",
			nil,
		)
	}
	if info.Cwd == nil || !filepath.IsAbs(*info.Cwd) || !sameDirectory(*info.Cwd, options.Cwd) {
		return nil, fail(
			ErrorReasonResumePreflightCwdMismatch,
			"Claude saved-session working directory does not match the request",
			nil,
		)
	}
	fileInfo, canonicalPath, err := regularTranscriptInfo(
		configDir,
		info.Path,
	)
	if err != nil {
		return nil, fail(
			ErrorReasonResumePreflightFileInvalid,
			"Claude saved transcript is not a regular file under the configured directory",
			err,
		)
	}
	return &resumeTarget{
		configDir:     configDir,
		sessionID:     info.SessionID,
		cwd:           options.Cwd,
		path:          filepath.Clean(info.Path),
		canonicalPath: canonicalPath,
		info:          fileInfo,
	}, nil
}

func queryResumeInfo(
	ctx context.Context,
	configDir string,
	sessionID string,
	cwd string,
) (claude.SessionInfoResult, error) {
	return claude.GetSessionInfo(
		ctx,
		sessionID,
		claude.SessionInfoOptions{
			Scope: claude.SessionQueryScope{ConfigDir: configDir, ProjectDir: cwd},
		},
	)
}

// ResumePreflightError carries the selected native source on a saved-session
// preflight failure. Only the enclosing agent.Error with reason
// ErrorReasonResumePreflightMissing proves that the expected material was absent.
type ResumePreflightError struct {
	Source HistorySource
	Cause  error
}

func (e *ResumePreflightError) Error() string { return "Claude saved-session preflight failed" }
func (e *ResumePreflightError) Unwrap() error { return e.Cause }

func (t *resumeTarget) verifyPostcheck(ctx context.Context) error {
	result, err := queryResumeInfo(ctx, t.configDir, t.sessionID, t.cwd)
	if err != nil {
		return resumePostcheckError(
			ErrorReasonResumePostcheckQueryFailed,
			"Claude saved-session metadata changed after identity confirmation",
			err,
		)
	}
	if result.Info == nil ||
		result.Coverage.Status != "complete" ||
		result.Coverage.ConfigDir != t.configDir ||
		result.Coverage.ProjectDir != t.cwd ||
		result.Info.SessionID != t.sessionID ||
		filepath.Clean(result.Info.Path) != t.path ||
		result.Info.Cwd == nil || !filepath.IsAbs(*result.Info.Cwd) ||
		!sameDirectory(*result.Info.Cwd, t.cwd) {
		return resumePostcheckError(
			ErrorReasonResumePostcheckMismatch,
			"Claude saved-session metadata no longer matches the confirmed identity",
			nil,
		)
	}
	currentInfo, canonicalPath, err := regularTranscriptInfo(
		t.configDir,
		result.Info.Path,
	)
	if err != nil ||
		canonicalPath != t.canonicalPath ||
		!os.SameFile(t.info, currentInfo) {
		return resumePostcheckError(
			ErrorReasonResumePostcheckFileChanged,
			"Claude saved transcript changed after identity confirmation",
			err,
		)
	}
	return nil
}

func resumePostcheckError(reason, message string, cause error) error {
	return adapterError(
		agent.ErrorNativeRejected,
		reason,
		message,
		cause,
	)
}

func resumeRejectedError() error {
	return adapterError(agent.ErrorNativeRejected,
		agent.ErrorReasonForCode("resume", agent.ErrorNativeRejected),
		"Claude refused to resume the saved session", nil)
}

func abortResumeAfterFailure(native *claude.Session, cause error) error {
	released, closeErr := native.AbortWithRelease()
	if closeErr != nil && !errors.Is(closeErr, claude.ErrResumeRejected) {
		cause = errors.Join(cause, adapterError(agent.ErrorUnavailable, agent.ErrorReasonForOperation("close", agent.ErrorReasonSuffixFailed), "Claude resume cleanup reported a native failure", nil))
	}
	return &agent.OpenFailure{Cause: cause, Released: released}
}

func regularTranscriptInfo(configDir, path string) (os.FileInfo, string, error) {
	if !filepath.IsAbs(configDir) || !filepath.IsAbs(path) {
		return nil, "", errors.New("absolute config and transcript paths required")
	}
	lexicalRoot := filepath.Clean(configDir)
	lexicalPath := filepath.Clean(path)
	if !pathWithin(lexicalRoot, lexicalPath) {
		return nil, "", errors.New("transcript is outside the configured directory")
	}
	entry, err := os.Lstat(lexicalPath)
	if err != nil {
		return nil, "", err
	}
	if !entry.Mode().IsRegular() || entry.Mode()&os.ModeSymlink != 0 {
		return nil, "", errors.New("transcript is not a regular non-symlink file")
	}
	opened, err := os.Stat(lexicalPath)
	if err != nil {
		return nil, "", err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(entry, opened) {
		return nil, "", errors.New("transcript identity changed while opening")
	}
	canonicalRoot, err := canonicalPath(lexicalRoot)
	if err != nil {
		return nil, "", err
	}
	canonicalFile, err := canonicalPath(lexicalPath)
	if err != nil {
		return nil, "", err
	}
	if !pathWithin(canonicalRoot, canonicalFile) {
		return nil, "", errors.New("transcript resolves outside the configured directory")
	}
	return opened, canonicalFile, nil
}

func canonicalPath(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("absolute path required")
	}
	return filepath.EvalSymlinks(filepath.Clean(path))
}

func pathWithin(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil &&
		relative != ".." &&
		!strings.HasPrefix(relative, ".."+string(filepath.Separator)) &&
		!filepath.IsAbs(relative)
}

func waitForResumeIdentity(
	ctx context.Context,
	native *claude.Session,
	target *resumeTarget,
) ([]claude.Received, *resumeTarget, error) {
	var buffered initBuffer
	for {
		received, err := native.Receive(ctx)
		if err != nil {
			if errors.Is(err, claude.ErrResumeRejected) {
				return nil, nil, resumeRejectedError()
			}
			reason := ErrorReasonResumeIdentityWaitFailed
			message := "wait for Claude resume identity"
			if ctx.Err() != nil {
				reason = ErrorReasonResumeIdentityTimeout
				message = "Claude did not confirm resume identity before the timeout"
				err = ctx.Err()
			}
			return nil, nil, adapterError(
				agent.ErrorUnavailable,
				reason,
				message,
				err,
			)
		}
		if received.Identity != nil {
			identity := received.Identity
			if identity.Err != nil {
				if errors.Is(identity.Err, claude.ErrResumeRejected) {
					return nil, nil, resumeRejectedError()
				}
				code, reason := agent.ErrorUnavailable, ErrorReasonResumeIdentityWaitFailed
				if errors.Is(identity.Err, claude.ErrProtocol) {
					code, reason = agent.ErrorNativeRejected, ErrorReasonResumeIdentityMismatch
				} else if errors.Is(identity.Err, context.DeadlineExceeded) || errors.Is(identity.Err, context.Canceled) {
					reason = ErrorReasonResumeIdentityTimeout
				}
				return nil, nil, adapterError(code, reason, "Claude read-only identity probe failed", nil)
			}
			if identity.SessionID != target.sessionID || !sameDirectory(identity.Cwd, target.cwd) {
				return nil, nil, adapterError(agent.ErrorNativeRejected, ErrorReasonResumeIdentityMismatch, "Claude status identity conflicts with the saved-session target", nil)
			}
			return buffered.events, target, nil
		}
		if received.Kind == claude.ReceivedNative {
			if err := verifyResumeInit(target, received.Event); err != nil {
				return nil, nil, err
			}
		}

		if err := buffered.add(received); err != nil {
			return nil, nil, err
		}
	}
}

func isResumeInit(event *claude.Event) bool {
	return event != nil &&
		event.Type == "system" &&
		event.Subtype == "init"
}

func verifyResumeInit(target *resumeTarget, event *claude.Event) error {
	if target == nil || !isResumeInit(event) {
		return nil
	}
	return target.verifyInit(event)
}

func (t *resumeTarget) verifyInit(event *claude.Event) error {
	if event.IsReplay != nil && *event.IsReplay {
		return adapterError(
			agent.ErrorNativeRejected,
			ErrorReasonResumeInitReplayed,
			"Claude returned replay material instead of a live init",
			nil,
		)
	}
	if event.SessionID == "" || event.SessionID != t.sessionID ||
		event.System == nil ||
		!sameDirectory(event.System.CWD, t.cwd) {
		return adapterError(
			agent.ErrorNativeRejected,
			ErrorReasonResumeIdentityConflict,
			"Claude init identity conflicts with the saved-session target",
			nil,
		)
	}
	return nil
}
