package conformance

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAntigravityOfficialRecordContinuation(t *testing.T) {
	driver, err := filepath.Abs(filepath.Join("..", "..", "..", "replay", "drivers", "antigravity", "javascript", "cli.mjs"))
	require.NoError(t, err)
	for _, mode := range []string{"model-rejected", "success"} {
		t.Run(mode, func(t *testing.T) {
			agent, drivers, env := isolatedCommands(t, t.TempDir(), "antigravity")
			writeExecutable(t, agent, os.Executable, "conformance-acp-agent", mode)
			require.NoError(t, os.Symlink(driver, filepath.Join(drivers, "agent-sdk-testify-antigravity")))
			fixture := prepareFixture(t, env, "--agent", "antigravity", "--case", "SDK-CASE-001", "--model", "gemini-4-neon")
			currentPath := filepath.Join(fixture, "current.json")
			materialsPath := filepath.Join(fixture, "packages", "index.json")
			previous := readFile(t, currentPath)
			previousMaterials := readFile(t, materialsPath)

			command := runTool(t, env, t.TempDir(), "", "official", "record", "--fixture-dir", fixture, "--cmd", agent, "--", "acp", "--stdio")
			t.Logf("record exit=%d stderr=%s", command.code, command.stderr)
			executions := array(fixtureIndex(t, fixture)["executions"])
			require.Len(t, executions, 1)
			indexed := obj(executions[0])
			t.Logf("execution status=%v connections=%v", indexed["status"], indexed["connections"])
			result := officialRunResult(t, fixture)
			require.NoFileExists(t, filepath.Join(fixture, "official.json"))
			require.Equal(t, true, result["cleanupComplete"])
			require.Equal(t, indexed["id"], result["executionId"])
			pkg := filepath.Join(fixture, "packages", str(result["materialId"]))
			run := filepath.Join(pkg, "record", str(result["id"]))
			execution := filepath.Join(pkg, "executions", str(indexed["id"]))
			aggregate := readJSON(t, filepath.Join(execution, "result.json"))
			require.Equal(t, indexed["connections"], aggregate["connections"])
			main := readJSON(t, filepath.Join(execution, "receipts", "main.result.json"))
			require.Equal(t, "passed", main["status"])
			require.Equal(t, "open", main["executionStatus"])
			require.Equal(t, true, readJSON(t, filepath.Join(run, "peers", "main.json"))["reaped"])
			report := readJSON(t, filepath.Join(run, "report.json"))

			if mode == "model-rejected" {
				require.Equal(t, 1, command.code, command.stderr)
				require.Equal(t, "failed", result["status"])
				require.Equal(t, "failed", indexed["status"])
				require.Equal(t, "failed", aggregate["status"])
				require.Equal(t, false, aggregate["publicationCommitted"])
				require.Equal(t, false, result["publicationCommitted"])
				require.Equal(t, []any{object{"id": "main", "status": "passed"}, object{"id": "probe", "status": "not-started"}}, aggregate["connections"])
				require.NoFileExists(t, filepath.Join(execution, "receipts", "probe.result.json"))
				require.NoFileExists(t, filepath.Join(run, "peers", "probe.json"))
				require.NoDirExists(t, filepath.Join(pkg, "material"))
				require.Equal(t, previous, readFile(t, currentPath))
				require.Equal(t, previousMaterials, readFile(t, materialsPath))
				require.Contains(t, array(report["gaps"]), "ACP request failed with code -32602")
			} else {
				require.Zero(t, command.code, command.stderr)
				require.Equal(t, "passed", result["status"])
				require.Equal(t, "passed", indexed["status"])
				require.Equal(t, true, result["publicationCommitted"])
				require.Equal(t, []any{object{"id": "main", "status": "passed"}, object{"id": "probe", "status": "passed"}}, aggregate["connections"])
				require.Equal(t, result["materialId"], currentMaterialID(t, fixture))
				require.Equal(t, report["sessionId"], report["resumedSessionId"])
			}
			mustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixture)
			_, verified := latestOfficialVerification(t, fixture)
			require.Equal(t, currentMaterialID(t, fixture), verified["materialId"])
			require.Equal(t, "passed", verified["status"])
			require.Equal(t, true, verified["cleanupComplete"])
		})
	}
}

func controlledACPAgent(mode string, input io.Reader, output io.Writer) error {
	decoder := json.NewDecoder(input)
	encoder := json.NewEncoder(output)
	prompts := 0
	resumed := false
	for {
		var request struct {
			ID     int
			Method string
			Params object
		}
		if err := decoder.Decode(&request); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		response := object{"jsonrpc": "2.0", "id": request.ID}
		result := object{}
		switch request.Method {
		case "initialize":
			result = object{"protocolVersion": 1, "authMethods": []object{{"id": "gemini-api-key"}}}
		case "authenticate", "session/set_mode":
		case "session/new", "session/resume":
			result["sessionId"] = "synthetic-acp-session"
			resumed = request.Method == "session/resume"
		case "session/set_config_option":
			if mode == "model-rejected" {
				response["error"] = object{"code": -32602, "message": "Unknown model ID"}
			} else {
				result["configOptions"] = []object{{"id": "model", "currentValue": request.Params["value"]}}
			}
		case "session/prompt":
			text := "ACP-REPLAY-ORCHID"
			if !resumed {
				if prompts >= 2 {
					return errors.New("unexpected additional prompt on main")
				}
				text = []string{"Ready", "Done"}[prompts]
				prompts++
			}
			if err := encoder.Encode(object{"jsonrpc": "2.0", "method": "session/update", "params": object{
				"sessionId": request.Params["sessionId"], "update": object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": text}},
			}}); err != nil {
				return err
			}
			result["stopReason"] = "end_turn"
		default:
			return fmt.Errorf("unexpected ACP method %s", request.Method)
		}
		if response["error"] == nil {
			response["result"] = result
		}
		if err := encoder.Encode(response); err != nil {
			return err
		}
	}
}

func TestAntigravityOfficialReplay(t *testing.T) {
	_, err := exec.LookPath("node")
	require.NoError(t, err, "the official Antigravity driver requires Node.js")
	driver, err := filepath.Abs(filepath.Join("..", "..", "..", "replay", "drivers", "antigravity", "javascript", "cli.mjs"))
	require.NoError(t, err)

	for _, caseID := range []string{
		"SDK-CASE-001", "SDK-CASE-005", "SDK-CASE-007", "SDK-CASE-010", "SDK-CASE-011",
		"SDK-CASE-013", "SDK-CASE-030", "session.close-and-release", "session.stop-core", "SDK-CASE-039",
	} {
		t.Run(caseID, func(t *testing.T) {
			_, drivers, env := isolatedCommands(t, t.TempDir(), "antigravity")
			require.NoError(t, os.Symlink(driver, filepath.Join(drivers, "agent-sdk-testify-antigravity")))
			fixture := prepareFixture(t, env, "--agent", "antigravity", "--case", caseID)
			mustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixture)
			root, verification := latestOfficialVerification(t, fixture)
			report := readJSON(t, filepath.Join(root, "replay-report.json"))
			require.Equal(t, "passed", report["status"])
			require.NotEmpty(t, report["sessionId"])
			connections := []string{"main"}
			if caseID == "SDK-CASE-001" {
				connections = append(connections, "probe")
				require.Equal(t, report["sessionId"], report["resumedSessionId"])
			}
			executions := array(verification["executions"])
			require.Len(t, executions, 1)
			ref := obj(executions[0])
			dir := filepath.Join(fixture, "packages", str(verification["materialId"]), "executions", str(ref["executionId"]), "receipts")
			for _, id := range connections {
				receipt := readJSON(t, filepath.Join(dir, id+".json"))
				require.Equal(t, "passed", receipt["status"], id)
				require.Equal(t, true, receipt["fullConsumption"], id)
				require.Equal(t, true, receipt["clientEOF"], id)
				require.Equal(t, true, receipt["cleanupComplete"], id)
				require.Equal(t, false, receipt["nativeLaunched"], id)
				process := readJSON(t, filepath.Join(dir, id+".process.json"))
				require.EqualValues(t, 0, process["exitCode"], id)
			}
		})
	}
}
