package conformance

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/coder/websocket"
)

// This driver deliberately uses only installed process contracts. It models the
// SDK launching the supplied executable, including SDKs that drop inherited FDs.
func controlledOfficialDriver(args []string) int {
	if len(args) != 4 || args[2] != "--request" {
		return 2
	}
	mode := args[0]
	var request conformanceDriverRequest
	if ReadJSONFile(args[3], &request) != nil {
		return 2
	}
	var runtime conformanceRuntime
	if ReadJSONFile(request.Runtime, &runtime) != nil || runtime.SchemaVersion != 1 {
		return 2
	}
	fixtureDir := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(runtime.Output))))
	var plan Object
	if ReadJSONFile(filepath.Join(request.Materials, "case.json"), &plan) != nil {
		return 2
	}
	if mode == "crash" {
		return 9
	}
	if mode == "hold-before" {
		driverCheckpoint(runtime.Output, mode)
		waitDriverCancellation()
		return 0
	}
	if mode == "cancel-before" {
		waitDriverCancellation()
		return 0
	}
	report := Object{"provider": plan["provider"], "caseId": plan["caseId"], "storyId": plan["storyId"], "status": "passed", "branchStatus": "passed", "gaps": []any{}, "captureStatus": "complete", "officialSDK": ControlledCodexSDK()}
	if mode == "python-sdk" {
		report["officialSDK"] = Object{"package": "openai-codex", "version": "0.0.0.dev0"}
	}
	if mode == "busy" && runtime.Replay {
		report["verifyBefore"] = driverAction(runtime.Output, args[1], "official", "verify")
		report["recordBefore"] = driverAction(runtime.Output, args[1], "agent", "record", "--cmd", "/usr/bin/false", "--", "app-server", "--listen", "stdio://")
		report["officialRecordBefore"] = driverAction(runtime.Output, args[1], "official", "record", "--cmd", "/usr/bin/false", "--", "app-server", "--listen", "stdio://")
	}
	report["host"] = Object{"home": os.Getenv("HOME"), "config": os.Getenv("CODEX_HOME"), "workspace": runtime.Workspace}

	if mode != "no-trigger" && mode != "reuse-ref" {
		peers := []conformanceCommand{runtime.Peer.conformanceCommand}
		if runtime.Peer.Probe != nil {
			peers = append(peers, *runtime.Peer.Probe)
		}
		for i, peer := range peers {
			cmd := exec.CommandContext(context.Background(), peer.Command, peer.Args...)
			cmd.Dir = runtime.Workspace
			cmd.Stderr = os.Stderr
			in, err := cmd.StdinPipe()
			if err != nil {
				return 3
			}
			out, err := cmd.StdoutPipe()
			if err != nil {
				return 3
			}
			if cmd.Start() != nil {
				return 3
			}
			if mode == "early-exit" {
				_ = in.Close()
				_ = cmd.Wait()
				return 5
			}
			// cwd is part of the native payload, not just a process directory.
			payload, marshalErr := json.Marshal(Object{"id": 1, "method": "conformance", "params": Object{"cwd": plan["project"]}})
			if marshalErr != nil {
				return 4
			}
			if _, err := fmt.Fprintln(in, string(payload)); err != nil {
				return 4
			}
			if _, err := bufio.NewReader(out).ReadBytes('\n'); err != nil {
				return 4
			}
			if mode == "cancel-during" || mode == "hold-during" {
				driverCheckpoint(runtime.Output, mode)
				waitDriverCancellation()
				_ = in.Close()
				_ = cmd.Wait()
				return 0
			}
			_ = in.Close()
			if cmd.Wait() != nil {
				return 5
			}
			if i == 0 && len(peers) > 1 {
				var finished Object
				if ReadJSONFile(filepath.Join(fixtureDir, "current.json"), &finished) != nil {
					return 5
				}
				report["currentAfterMain"] = finished["materialId"]
				notices, err := os.ReadFile(filepath.Join(runtime.Output, "peer-main.results.jsonl"))
				if err != nil {
					return 5
				}
				lines := strings.Split(strings.TrimSpace(string(notices)), "\n")
				if len(lines) != 2 || json.Unmarshal([]byte(lines[1]), &finished) != nil {
					return 5
				}
				report["mainResultHasMaterial"] = finished["material"] != nil
			}
		}
	}

	if mode == "lost-notice" || mode == "partial-notice" {
		path := filepath.Join(runtime.Output, "peer-main.results.jsonl")
		data, err := os.ReadFile(path)
		if err != nil {
			return 6
		}
		if mode == "lost-notice" {
			data = nil
		} else {
			data = data[:len(data)-1]
		}
		if os.WriteFile(path, data, 0o600) != nil {
			return 6
		}
	}
	if mode == "hold-after" {
		driverCheckpoint(runtime.Output, mode)
		waitDriverCancellation()
	}
	if mode == "local" {
		data, err := os.ReadFile(filepath.Join(runtime.Output, "peer-main.results.jsonl"))
		var finished, execution Object
		rows := strings.Split(strings.TrimSpace(string(data)), "\n")
		if err != nil || len(rows) != 2 || json.Unmarshal([]byte(rows[1]), &finished) != nil || ReadJSONFile(filepath.Join(fixtureDir, "packages", Str(finished["materialId"]), filepath.FromSlash(Str(finished["execution"]))), &execution) != nil {
			return 6
		}
		host, hostErr := os.Stat(os.Getenv("CODEX_HOME"))
		overlay, overlayErr := os.Stat(filepath.Join(fixtureDir, "runtime", "executions", Str(execution["executionId"]), "config"))
		if hostErr != nil || overlayErr != nil || !os.SameFile(host, overlay) {
			return 6
		}
		report["hostRetainedExecution"] = true
	}
	if mode == "bad-result" {
		_ = os.WriteFile(filepath.Join(runtime.Output, "result.json"), []byte("{"), 0o600)
		return 0
	}
	if mode == "wrong-hash" || mode == "replay-schema-missing" || mode == "process-passed-error" {
		data, err := os.ReadFile(filepath.Join(runtime.Output, "peer-main.results.jsonl"))
		if err != nil {
			return 6
		}
		rows := strings.Split(strings.TrimSpace(string(data)), "\n")
		var finished Object
		if len(rows) != 2 || json.Unmarshal([]byte(rows[1]), &finished) != nil {
			return 6
		}
		path := Str(finished["receipt"])
		if mode == "process-passed-error" {
			path = Str(finished["processReceipt"])
		}
		path = filepath.Join(fixtureDir, "packages", Str(finished["materialId"]), filepath.FromSlash(path))
		var receipt Object
		if ReadJSONFile(path, &receipt) != nil {
			return 6
		}
		switch mode {
		case "wrong-hash":
			receipt["recordingSHA256"] = "wrong"
		case "replay-schema-missing":
			delete(receipt, "schemaVersion")
		case "process-passed-error":
			receipt["error"] = "synthetic process receipt failure"
		}
		if WriteJSONFile(path, receipt) != nil {
			return 6
		}
	}
	if mode == "process-not-started" {
		path := filepath.Join(runtime.Output, "peer-main.process.json")
		var process Object
		if ReadJSONFile(path, &process) != nil {
			return 6
		}
		process["started"] = false
		if WriteJSONFile(path, process) != nil {
			return 6
		}
	}

	if mode == "reuse-ref" {
		var paths map[string]string
		if ReadJSONFile(filepath.Join(fixtureDir, "reuse-reference.json"), &paths) != nil {
			return 6
		}
		for name, source := range paths {
			data, err := os.ReadFile(source)
			if err != nil || os.WriteFile(filepath.Join(runtime.Output, name), data, 0o600) != nil {
				return 6
			}
		}
	}
	if mode == "business-failed" {
		report["status"], report["branchStatus"] = "failed", "failed"
	}
	if mode == "incomplete-capture" {
		report["captureStatus"] = "partial"
	}
	if mode == "wrong-ref" {
		path := filepath.Join(runtime.Output, "peer-main.results.jsonl")
		data, err := os.ReadFile(path)
		if err != nil {
			return 6
		}
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		var value Object
		if len(lines) != 2 || json.Unmarshal([]byte(lines[1]), &value) != nil {
			return 6
		}
		value["executionId"] = "unrelated-execution"
		encoded, err := json.Marshal(value)
		if err != nil {
			return 6
		}
		if os.WriteFile(path, []byte(lines[0]+"\n"+string(encoded)+"\n"), 0o600) != nil {
			return 6
		}
	}
	if mode == "credential-leak" {
		report["selectedCredential"] = os.Getenv("OPENAI_API_KEY")
	}
	outcome := Object{"status": report["status"], "sdk": report["officialSDK"]}
	if mode == "proxy-leak" {
		report["selectedProxy"] = os.Getenv("HTTPS_PROXY")
		outcome["message"] = report["selectedProxy"]
		nested := filepath.Join(runtime.Output, "diagnostics")
		if os.Mkdir(nested, 0o700) != nil ||
			WriteJSONFile(filepath.Join(nested, "safe.json"), Object{"status": "retained"}) != nil ||
			WriteJSONFile(filepath.Join(nested, "unsafe.json"), Object{"proxy": report["selectedProxy"]}) != nil {
			return 7
		}
	}
	reportName := "report.json"
	if runtime.Replay {
		reportName = "replay-report.json"
	}
	if WriteJSONFile(filepath.Join(runtime.Output, reportName), report) != nil {
		return 7
	}
	if WriteJSONFile(filepath.Join(runtime.Output, "result.json"), outcome) != nil {
		return 7
	}
	return 0
}

func driverAction(output, binary string, args ...string) int {
	fixtureDir := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(output))))
	// Fixture flags precede native argv, exactly as the installed CLI requires.
	offset := len(args)
	for i, arg := range args {
		if arg == "--" {
			offset = i
			break
		}
	}
	argv := append([]string{}, args[:offset]...)
	argv = append(argv, "--fixture-dir", fixtureDir)
	argv = append(argv, args[offset:]...)
	cmd := exec.CommandContext(context.Background(), binary, argv...)
	err := cmd.Run()
	if err == nil {
		return 0
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	return -1
}

func waitDriverCancellation() {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGTERM, os.Interrupt)
	defer signal.Stop(ch)
	<-ch
}

// A native service substitute exercises ownership and two real WebSocket
// connections without invoking an installed Agent or an SDK.
func controlledNativeService(endpoint, tokenFile string) int {
	token, err := os.ReadFile(tokenFile)
	if err != nil {
		return 2
	}
	var config net.ListenConfig
	listener, err := config.Listen(context.Background(), "tcp", strings.TrimPrefix(endpoint, "ws://"))
	if err != nil {
		return 2
	}
	server := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+strings.TrimSpace(string(token)) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		for {
			kind, _, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			if err := conn.Write(r.Context(), kind, []byte(RemoteReply)); err != nil {
				return
			}
		}
	})}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(ch)
	<-ch
	_ = server.Close()
	if err := <-done; !errors.Is(err, http.ErrServerClosed) {
		return 2
	}
	return 0
}

func driverCheckpoint(output, stage string) {
	_ = WriteJSONFile(filepath.Join(output, "checkpoint.json"), Object{"pid": os.Getpid(), "stage": stage})
}
