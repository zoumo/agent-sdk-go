package record

import (
	"errors"
	"path/filepath"
	"reflect"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

func preparePiExtension(run lifecycle.RecordContext, plan tool.Object) error {
	origin := run.Execution().Artifact.OfficialOrigin
	dir := filepath.Join(run.Fixture().ResourceRoot, "official", origin.RunID, corpus.PiExtensionDirectory)
	path := filepath.Join(dir, corpus.PiExtensionFilename)
	digest, err := tool.FileDigest(path)
	if err != nil {
		return err
	}
	if digest != corpus.PiExtensionSHA256 {
		return errors.New("staged Pi extension differs from its pinned Go SDK source")
	}
	var config tool.Object
	if err := tool.ReadJSON(filepath.Join(dir, "session.json"), &config); err != nil {
		return err
	}
	caseID := tool.Str(plan["caseId"])
	transport := corpus.PiMCPTransport(caseID)
	expected := corpus.PiExtensionConfig(caseID)
	if transport != "" {
		servers := tool.Array(config["mcpServers"])
		if len(config) != 1 || len(servers) != 1 ||
			tool.Obj(servers[0])["name"] != "fixture" || tool.Obj(tool.Obj(servers[0])["config"])["type"] != transport {
			return errors.New("staged Pi MCP configuration differs from the selected transport")
		}
	} else if !reflect.DeepEqual(config, expected) {
		return errors.New("staged Pi extension configuration differs from the selected case")
	}
	plan["args"] = append(tool.Strings(plan["args"]), "--no-extensions", "--no-skills",
		"--no-context-files", "--no-prompt-templates", "-e", path)
	if transport != "" {
		plan["args"] = append(tool.Strings(plan["args"]), corpus.PiMCPBuiltinArgs()...)
	}
	plan["piExtension"] = corpus.PiExtensionIdentity()
	return corpus.ValidatePiExtensionPlan(plan)
}
