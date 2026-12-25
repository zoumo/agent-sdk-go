// Package official owns official SDK driver orchestration and its evidence.
package official

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"time"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/data"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
	"github.com/zoumo/agent-sdk-go/replay/internal/native"
	"github.com/zoumo/agent-sdk-go/replay/internal/protocol"
	"github.com/zoumo/agent-sdk-go/replay/internal/protocol/capture"
	"github.com/zoumo/agent-sdk-go/replay/internal/record"
)

type RecordOptions struct {
	FixtureDir     string
	URL            string
	TokenFile      string
	Command        string
	NativeArgs     []string
	Timeout        time.Duration
	ConnectTimeout time.Duration
}

// Record owns only the driver and orchestration facts. Each SDK peer starts
// the public record command, which owns its normal execution and publication.
func Record(ctx context.Context, o RecordOptions) (runErr error) {
	if o.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, o.Timeout)
		defer cancel()
	}
	fixture, err := lifecycle.OpenFixture(o.FixtureDir)
	if err != nil {
		return err
	}
	plan, err := lifecycle.LoadPlan(fixture)
	if err != nil {
		return err
	}
	if fixture.Source.Kind == "plan" || fixture.Source.Provenance == "consumer" {
		return errors.New("record source has no official driver")
	}
	bound, err := catalog.Load(data.Behavior(), catalog.Selection{Provider: fixture.AgentType, Case: tool.Str(plan["caseId"]), Model: tool.Str(plan["model"])})
	if err != nil {
		return err
	}
	if err := catalog.CheckVerifierPlan(plan, bound); err != nil {
		return err
	}
	if corpus.LoopbackModelFailure(plan) && (o.URL != "" || o.TokenFile != "") {
		return errors.New("loopback failure requires a local native executable")
	}
	if o.URL != "" || o.TokenFile != "" {
		if o.Command != "" || len(o.NativeArgs) > 0 {
			return errors.New("remote target excludes local executable and arguments")
		}
		if err := (&capture.ConnectOptions{URL: o.URL, TokenFile: o.TokenFile}).Validate(); err != nil {
			return err
		}
		path, err := filepath.EvalSymlinks(o.TokenFile)
		if err != nil {
			return err
		}
		if rel, err := filepath.Rel(filepath.Dir(fixture.ResourceRoot), path); err == nil && filepath.IsLocal(rel) {
			runtimeRelative, runtimeErr := filepath.Rel(fixture.ResourceRoot, path)
			if runtimeErr != nil || !filepath.IsLocal(runtimeRelative) {
				return errors.New("token file must be outside fixture evidence (use runtime or an external file)")
			}
		}
	} else {
		o.Command, err = tool.ValidateCommand(o.Command)
		if err != nil {
			return err
		}
		if err := protocol.ValidateNativeArgs(fixture.AgentType, o.NativeArgs); err != nil {
			return err
		}
	}
	driver, err := ResolveDriver(fixture.AgentType)
	if err != nil {
		return err
	}
	driverHash, err := tool.FileDigest(driver)
	if err != nil {
		return err
	}
	activity, err := lifecycle.BeginOfficialWithContext(ctx, o.FixtureDir, "record")
	if err != nil {
		return err
	}
	o.FixtureDir, fixture = activity.FixtureDir, activity.Fixture
	result := tool.Object{"schemaVersion": 3, "id": activity.ID, "fixtureId": fixture.FixtureID, "mode": "record", "status": "failed", "cleanupComplete": true, "case": plan["caseId"], "agentType": fixture.AgentType, "driver": tool.Object{"sha256": driverHash}, "startedAt": time.Now().UTC().Format(time.RFC3339Nano)}
	if fixture.Source.Behavior != nil {
		result["behavior"] = fixture.Source.Behavior
	}
	defer func() {
		result["completedAt"] = time.Now().UTC().Format(time.RFC3339Nano)
		if runErr != nil {
			result["error"] = runErr.Error()
		} else {
			result["status"] = "passed"
		}
		runErr = errors.Join(runErr, activity.Complete(result))
	}()
	root := activity.Dir
	private := filepath.Join(fixture.ResourceRoot, "official", activity.ID)
	if err := os.MkdirAll(filepath.Join(private, "tmp"), 0o700); err != nil {
		return err
	}
	if fixture.AgentType == "claude" {
		defer func() { runErr = errors.Join(runErr, activity.ClearClaudeCredentials()) }()
	}
	if caseID := tool.Str(plan["caseId"]); corpus.IsPiExtensionCase(fixture.AgentType, caseID) {
		if o.URL != "" {
			return errors.New("recording a Pi extension requires a local executable")
		}
		if err := stagePiExtension(driver, private, caseID); err != nil {
			return err
		}
	}
	env, err := lifecycle.RecordEnvironment(fixture)
	if err != nil {
		return err
	}
	route := fixture.Routes["record"]
	// These are the normal stable route slots, rebound by agent record. There
	// is no second protocol workspace or SDK-specific transport implementation.
	plan["project"] = route.Workspace
	plan["args"] = o.NativeArgs
	plan["stdinEOFAction"] = native.StdinEOFAction(fixture.AgentType, plan, true)
	seedRoot := ""
	if plan["driverProfile"] == "existing-children" && !corpus.SelfSeededChildren(plan) {
		seedRoot = fixture.HistorySeed
		if fixture.AgentType == "claude" {
			plan["args"] = append(tool.Strings(plan["args"]), "--resume", tool.Str(tool.Obj(plan["historySeed"])["sessionId"]))
		}
	}
	runtime := newDriverRuntime(root, route.Workspace, env["HOME"], env[driverConfigKey[fixture.AgentType]], filepath.Join(root, "raw"), filepath.Join(private, "tmp"), seedRoot, false)
	var service interface {
		URL() string
		TokenFile() string
		Start(context.Context, native.Options, tool.Object) error
		Close() error
		Stopped() bool
		ProcessID() int
		Evidence() tool.Object
	}
	if plan["driverProfile"] == "remote-close" && o.URL == "" {
		if err := os.MkdirAll(private, 0o700); err != nil {
			return err
		}
		service, err = native.ReserveRecordService(ctx, private)
		if err != nil {
			return err
		}
		o.URL, o.TokenFile = service.URL(), service.TokenFile()
		defer func() {
			cleanupErr := service.Close()
			if cleanupErr == nil {
				if pid := service.ProcessID(); pid > 0 {
					runErr = errors.Join(runErr, activity.TrackProcess("service", "stopped", pid))
				}
			} else {
				result["cleanupComplete"] = false
			}
			cleanup := tool.Object{}
			readErr := tool.ReadJSON(filepath.Join(private, "remote-service.json"), &cleanup)
			result["remoteService"] = tool.Object{"owned": true, "cleanupComplete": cleanupErr == nil && readErr == nil, "native": service.Evidence(), "cleanup": cleanup}
			runErr = errors.Join(runErr, readErr)
			runErr = errors.Join(runErr, cleanupErr)
		}()
	} else if o.URL != "" {
		result["remoteService"] = tool.Object{"owned": false}
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	ids := lifecycle.ConnectionIDs(fixture.Source, plan)
	launchEnv, err := activity.AuthorizeRecord(driverHash, ids)
	if err != nil {
		return err
	}
	if corpus.AntigravityOfficialLogin(plan) {
		if err := activity.TrackProcess("driver", "not-started", 0); err != nil {
			return err
		}
		origin, err := activity.RecordOrigin()
		if err != nil {
			return err
		}
		if err := record.PrepareOfficial(ctx, record.Prepared{
			FixtureDir: activity.FixtureDir,
			Connection: "main",
			Args:       []string{"--fixture-dir", activity.FixtureDir, "--cmd", o.Command, "--"},
			NativeArgs: o.NativeArgs,
			Command:    o.Command,
			Target:     "local",
			Timeout:    o.Timeout,
		}, origin); err != nil {
			return err
		}
	}
	peers := make(map[string]tool.Command, len(ids))
	for _, id := range ids {
		args := []string{"agent", "record", "--fixture-dir", o.FixtureDir, "--connection", id}
		if o.Timeout > 0 {
			args = append(args, "--timeout", o.Timeout.String())
		}
		if o.URL != "" {
			args = append(args, "--url", o.URL, "--token-file", o.TokenFile)
			if service != nil {
				args = append(args, "--connect-timeout", "15s")
			} else if o.ConnectTimeout > 0 {
				args = append(args, "--connect-timeout", o.ConnectTimeout.String())
			}
		} else {
			args = append(args, "--cmd", o.Command, "--")
			args = append(args, o.NativeArgs...)
		}
		peers[id] = tool.Command{Command: self, Args: args, Env: launchEnv}
	}
	var serviceDone chan error
	var cancelService context.CancelFunc
	if service != nil {
		var serviceContext context.Context
		serviceContext, cancelService = context.WithCancel(ctx)
		serviceDone = make(chan error, 1)
		go func() {
			execution, err := waitRecordStart(serviceContext, o.FixtureDir, fixture, filepath.Join(root, "peer-main.results.jsonl"))
			if err != nil {
				serviceDone <- err
				return
			}
			runtimePlanPath := filepath.Join(filepath.Dir(execution.Home), "record-plan.json")
			runtimePlan, err := waitRecordPlan(serviceContext, runtimePlanPath)
			if err != nil {
				serviceDone <- err
				return
			}
			runtimeEnv, err := lifecycle.RecordEnvironment(fixture)
			if err != nil {
				serviceDone <- err
				return
			}
			maps.Copy(runtimeEnv, execution.Env)
			runtimePlan["cli"], runtimePlan["args"] = o.Command, o.NativeArgs
			nativeOptions := native.Options{CLI: o.Command, RuntimeEnv: runtimeEnv, ProbeProcess: func(state string, pid int) error { return activity.TrackProcess("service-probe", state, pid) }}
			if err := native.PrepareNative(serviceContext, &nativeOptions, runtimePlan, filepath.Dir(execution.Home)); err != nil {
				serviceDone <- err
				return
			}
			if err := tool.WriteJSON(runtimePlanPath, runtimePlan); err != nil {
				serviceDone <- err
				return
			}
			execution.RuntimeEnv = runtimeEnv
			materialPlanPath := filepath.Join(filepath.Dir(runtimePlanPath), "material-plan.json")
			if err := tool.WriteJSON(materialPlanPath, corpus.MaterialPlanFromRuntime(runtimePlan)); err != nil {
				serviceDone <- err
				return
			}
			if err := lifecycle.SaveNativePreparation(o.FixtureDir, fixture, *execution, runtimePlan, runtimePlanPath, materialPlanPath); err != nil {
				serviceDone <- err
				return
			}
			runtimePlan["project"] = execution.Workspace
			if err := activity.TrackProcess("service", "launching", 0); err != nil {
				serviceDone <- err
				return
			}
			nativeOptions.ProcessStarted = func(pid int) error { return activity.TrackProcess("service", "started", pid) }
			serviceErr := service.Start(serviceContext, nativeOptions, runtimePlan)
			if service.ProcessID() == 0 {
				serviceErr = errors.Join(serviceErr, activity.TrackProcess("service", "not-started", 0))
			}
			serviceDone <- serviceErr
		}()
	}
	stopService := func() error {
		if serviceDone != nil {
			cancelService()
			err := <-serviceDone
			serviceDone = nil
			return err
		}
		return nil
	}
	quarantineDriverEvidence := false
	run, driverErr := runDriver(ctx, driverRunOptions{
		Activity:   activity,
		Driver:     driver,
		Env:        env,
		Workspace:  route.Workspace,
		Root:       root,
		PrivateDir: private,
		Material:   corpus.MaterialPlanFromRuntime(plan),
		Runtime:    runtime,
		Peers:      peers,
		ReportFile: "report.json",
		Inspect: func(outcome, report tool.Object, _ error) error {
			inspectErr := validateBusinessEvidence(fixture.AgentType, plan, bound, outcome, report)
			if fixture.AgentType == "codex" && plan["caseId"] == "SDK-CASE-062" && report["commandMarkerAbsent"] != true {
				inspectErr = errors.Join(inspectErr, errors.New("recording lacks the canceled command's filesystem check"))
			}
			refs, refErr := officialRecordReferences(o.FixtureDir, fixture, root, ids)
			inspectErr = errors.Join(inspectErr, refErr)
			if refErr == nil && len(refs) > 0 {
				result["executionId"] = refs[0]["executionId"]
				materialID := tool.Str(tool.Obj(refs[0]["started"])["materialId"])
				result["materialId"] = materialID
				executionRefs, executionErr := executionReferences(o.FixtureDir, materialID, refs)
				result["executions"] = executionRefs
				inspectErr = errors.Join(inspectErr, executionErr)
			}

			// The parent report is produced after material closure. Apply the
			// capture credential check at its driver-run evidence location.
			var scan string
			var scanErr error
			switch fixture.AgentType {
			case "claude":
				values, err := activity.ClaudeCredentials(ids)
				if err != nil {
					scan, scanErr = "unavailable", err
				} else {
					sources := corpus.ClaudeCredentialSources{PreparedConfig: lifecycle.PrivateConfigRoot(o.FixtureDir), SavedValues: values}
					scan, scanErr = corpus.ScanClaudeCaptureCredentials(root, sources, env)
				}
				quarantineDriverEvidence = scanErr != nil
				if quarantineDriverEvidence {
					result["credentialScan"] = scan
					return scanErr
				}
			case "codex":
				scan, scanErr = corpus.ScanCodexCaptureCredentials(root, fixture.Config, lifecycle.PrivateConfigRoot(o.FixtureDir), env)
			default:
				scan, scanErr = corpus.ScanCaptureCredentialsWithPlan(root, plan, env)
			}
			result["credentialScan"] = scan
			return errors.Join(inspectErr, scanErr)
		},
	})
	runErr = driverErr
	runErr = errors.Join(runErr, stopService())
	if run == nil {
		return runErr
	}
	process := maps.Clone(run.Process)
	delete(process, "pid")
	result["driverProcess"] = process
	if run.ProcessGroupFailed {
		result["cleanupComplete"] = false
	} else if quarantineDriverEvidence {
		if err := os.Rename(root, filepath.Join(private, "quarantined")); err != nil {
			result["cleanupComplete"] = false
			return errors.Join(runErr, err)
		}
		if err := os.Mkdir(root, 0o700); err != nil {
			result["cleanupComplete"] = false
			return errors.Join(runErr, err)
		}
	}

	return runErr
}

// References come exclusively from each launcher's actual notification pipe.
// No directory inventory, latest execution or caller-supplied success is used.
func officialRecordReferences(fixtureDir string, fixture *lifecycle.Fixture, root string, ids []string) ([]tool.Object, error) {
	refs, err := collectPeerReferences(ids, func(id string) (tool.Object, error) {
		return recordReference(fixtureDir, fixture, root, id)
	})
	if err != nil {
		return refs, err
	}
	final := 0
	for _, ref := range refs {
		if len(tool.Obj(tool.Obj(ref["finished"])["material"])) > 0 {
			final++
		}
	}
	if final != 1 {
		return refs, errors.New("official record requires exactly one final material notification")
	}
	return refs, nil
}

func recordReference(fixtureDir string, fixture *lifecycle.Fixture, root, id string) (tool.Object, error) {
	ref, execution, _, err := readPeerReference(fixtureDir, fixture, root, id, "record", func(execution lifecycle.Execution) error {
		return execution.Validate(*fixture)
	})
	if err != nil {
		return ref, err
	}
	reservedID := execution.Artifact.ID
	descriptor, err := corpus.ReadMaterialDescriptor(lifecycle.MaterialRoot(fixtureDir, reservedID))
	if err != nil {
		return ref, err
	}
	if descriptor == nil || descriptor.ID != reservedID {
		return ref, errors.New("record did not publish its reserved material")
	}
	material := *descriptor
	if err := corpus.ValidateCore(material.Path, material); err != nil {
		return ref, err
	}
	ref["material"] = material
	finished := tool.Obj(ref["finished"])
	if notifiedMaterial := tool.Obj(finished["material"]); len(notifiedMaterial) > 0 {
		if notifiedMaterial["id"] != material.ID || notifiedMaterial["planSHA256"] != material.PlanSHA256 || notifiedMaterial["manifestSHA256"] != material.ManifestSHA256 || notifiedMaterial["recordingSHA256"] != material.RecordingSHA256 {
			return ref, errors.New("final material notification differs from published capture")
		}
	} else if len(execution.Connections) == 1 {
		return ref, errors.New("final material notification is absent")
	}
	var receipt tool.Object
	receiptPath, err := lifecycle.ResolvePackageReference(fixtureDir, material.ID, tool.Str(finished["receipt"]))
	if err != nil {
		return ref, err
	}
	if err := tool.ReadJSON(receiptPath, &receipt); err != nil {
		return ref, err
	}
	if receipt["captureStatus"] != "complete" || receipt["cleanupComplete"] != true {
		return ref, errors.New("capture is incomplete")
	}
	return ref, nil
}

func environment(values map[string]string) []string {
	out := make([]string, 0, len(values))
	for key, value := range values {
		out = append(out, key+"="+value)
	}
	return out
}
