package record

import (
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
	"github.com/zoumo/agent-sdk-go/replay/internal/history"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

func preparePiAdmission(run lifecycle.RecordContext, plan tool.Object) error {
	switch plan["caseId"] {
	case "SDK-CASE-005", "SDK-CASE-006", "SDK-CASE-008", "SDK-CASE-009", "SDK-CASE-010", "SDK-CASE-011",
		"SDK-CASE-031", "SDK-CASE-043", "SDK-CASE-044", "SDK-CASE-045", "SDK-CASE-046", "SDK-CASE-047", "SDK-CASE-065":
	default:
		return nil
	}
	if plan["cliVersion"] != corpus.PiVersion {
		return errors.New("pi: admission requires the pinned native CLI")
	}
	plan["piAdmission"] = true
	args := tool.Strings(plan["args"])
	if !corpus.IsPiExtensionCase("pi", tool.Str(plan["caseId"])) {
		args = append(args, "--no-extensions", "--no-skills", "--no-context-files", "--no-prompt-templates")
	}
	if plan["caseId"] == "SDK-CASE-043" || corpus.PiContinuation(plan) {
		args = append(args, "--session-dir", piAdmissionSessionDir(run))
	}
	if plan["caseId"] == "SDK-CASE-045" {
		var err error
		args, err = piSystemPromptArgs(run, plan, args, "open")
		if err != nil {
			return err
		}
	}
	plan["args"] = args
	return nil
}

func piAdmissionSessionDir(run lifecycle.RecordContext) string {
	return filepath.Join(run.Execution().Config, "sessions", "admission")
}

func piAdmissionArgs(run lifecycle.RecordContext, plan tool.Object, args []string) ([]string, error) {
	if run.Connection() != "probe" || !corpus.PiContinuation(plan) {
		return args, nil
	}
	args = slices.Clone(args)
	saved, err := piResumeFile(piAdmissionSessionDir(run), run.Execution().Workspace,
		filepath.Join(piAdmissionPrivate(run), "pi-resume.json"))
	if err != nil {
		return nil, err
	}
	if plan["caseId"] == "SDK-CASE-045" {
		index := slices.Index(args, "--append-system-prompt")
		if index < 0 || index+1 >= len(args) {
			return nil, errors.New("pi: admission Open omitted its appended instruction")
		}
		args, err = piSystemPromptArgs(run, plan, slices.Delete(args, index, index+2), "resume")
		if err != nil {
			return nil, err
		}
	}
	return append(args, "--session", saved), nil
}

func piResumeFile(dir, workspace, handoff string) (string, error) {
	var continuation struct{ SessionID, File, SHA256 string }
	if err := tool.ReadJSON(handoff, &continuation); err != nil {
		return "", err
	}
	if !filepath.IsLocal(continuation.File) || filepath.Base(continuation.File) != continuation.File {
		return "", errors.New("pi: continuation supplied a nonlocal history filename")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	info, err := root.Lstat(continuation.File)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("pi: continuation requires a regular saved session")
	}
	data, err := root.ReadFile(continuation.File)
	if err != nil {
		return "", err
	}
	if tool.DigestBytes(data) != continuation.SHA256 {
		return "", errors.New("pi: saved session changed before Resume")
	}
	target := "config/sessions/admission/" + continuation.File
	binding, err := history.Identify("pi", target, data, workspace)
	if err != nil {
		return "", err
	}
	if binding.SessionID != continuation.SessionID || binding.Project != workspace {
		return "", errors.New("pi: saved session identity or workspace differs from main")
	}
	return filepath.Join(dir, continuation.File), nil
}

func piAdmissionPrivate(run lifecycle.RecordContext) string {
	return filepath.Join(run.Fixture().ResourceRoot, "official", run.Execution().Artifact.OfficialOrigin.RunID)
}

func piSystemPromptArgs(run lifecycle.RecordContext, plan tool.Object, args []string, phase string) ([]string, error) {
	params := tool.Obj(tool.Obj(plan["scenario"])["parameters"])
	prompt := tool.Str(tool.Obj(params["additionalSystemPrompt"])[phase])
	if prompt == "" {
		return nil, errors.New("pi: admission phase lacks its appended instruction")
	}
	dir := piAdmissionPrivate(run)
	path := filepath.Join(dir, "pi-system-prompt-"+phase+".txt")
	if err := tool.WriteFiles(dir, tool.Object{filepath.Base(path): prompt}); err != nil {
		return nil, err
	}
	return append(args, "--append-system-prompt", path), nil
}
