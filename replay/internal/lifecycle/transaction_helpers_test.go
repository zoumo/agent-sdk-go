package lifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
)

type recordPolicyFunc struct {
	prepare  func(context.Context, RecordContext, RecordProbeTracker) (tool.Object, error)
	capture  func(context.Context, RecordContext) error
	finalize func(context.Context, RecordContext) (*corpus.Material, error)
}

func (p recordPolicyFunc) Prepare(ctx context.Context, run RecordContext, trackProbe RecordProbeTracker) (tool.Object, error) {
	return p.prepare(ctx, run, trackProbe)
}

func (p recordPolicyFunc) Capture(ctx context.Context, run RecordContext) error {
	return p.capture(ctx, run)
}

func (p recordPolicyFunc) Package(ctx context.Context, run RecordContext) (*corpus.Material, error) {
	return p.finalize(ctx, run)
}

func prepareRecordTransactionFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	config := filepath.Join(root, "config")
	require.NoError(t, os.MkdirAll(home, 0o700))
	require.NoError(t, os.MkdirAll(config, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(config, "auth.json"), []byte("{\"syntheticToken\":\"private\"}\n"), 0o600))
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", config)
	plan := filepath.Join(root, "plan.json")
	require.NoError(t, tool.WriteJSON(plan, tool.Object{
		"version":       1,
		"agentType":     "codex",
		"caseId":        "synthetic-record-transaction",
		"driverProfile": "consumer",
		"project":       filepath.Join(root, "project"),
		"model":         "synthetic-model",
		"cliVersion":    "synthetic-native",
		"scenario": tool.Object{
			"files":      tool.Object{"fixture.txt": "fixture\n"},
			"parameters": tool.Object{"keep": 9007199254740993},
		},
	}))
	fixtureDir := filepath.Join(root, "fixture")
	_, err := Prepare(PrepareOptions{FixtureDir: fixtureDir, Plan: plan})
	require.NoError(t, err)
	return fixtureDir
}

func prepareMultiRecordTransactionFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	config := filepath.Join(root, "config")
	require.NoError(t, os.MkdirAll(home, 0o700))
	require.NoError(t, os.MkdirAll(config, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(config, "auth.json"), []byte("{\"syntheticToken\":\"private\"}\n"), 0o600))
	fixtureDir := filepath.Join(root, "fixture")
	_, err := Prepare(PrepareOptions{FixtureDir: fixtureDir, Agent: "codex", Case: "SDK-CASE-032"})
	require.NoError(t, err)
	return fixtureDir
}

func successfulRecordPolicy(t *testing.T, packages *int) recordPolicyFunc {
	t.Helper()
	return recordPolicyFunc{
		prepare: func(_ context.Context, run RecordContext, _ RecordProbeTracker) (tool.Object, error) {
			return run.Plan(), nil
		},
		capture: func(_ context.Context, run RecordContext) error {
			if err := os.MkdirAll(filepath.Join(run.ArtifactRoot(), "raw"), 0o700); err != nil {
				return err
			}
			if run.Connection() == "main" {
				if err := os.WriteFile(filepath.Join(run.ArtifactRoot(), "raw", "raw.jsonl"), []byte("{\"frame\":1}\n"), 0o600); err != nil {
					return err
				}
			} else {
				if err := os.MkdirAll(filepath.Join(run.ArtifactRoot(), "remote-probe", "raw"), 0o700); err != nil {
					return err
				}
				if err := os.WriteFile(filepath.Join(run.ArtifactRoot(), "remote-probe", "raw", "raw.jsonl"), []byte("{\"probe\":1}\n"), 0o600); err != nil {
					return err
				}
			}
			if err := os.MkdirAll(filepath.Dir(run.ConnectionReceipt()), 0o700); err != nil {
				return err
			}
			return tool.WriteJSON(run.ConnectionReceipt(), tool.Object{
				"captureStatus": "complete", "cleanupComplete": true, "clientEOF": true,
				"nativeLaunched": true, "reaped": true, "nativeExitCode": 0, "frames": 0,
			})
		},
		finalize: func(_ context.Context, run RecordContext) (*corpus.Material, error) {
			*packages++
			plan := run.Plan()
			sourcePlanSHA256 := ""
			execution := run.Execution()
			if execution.Artifact.OfficialOrigin != nil {
				sourcePlan, err := os.ReadFile(run.Fixture().Source.Path)
				if err != nil {
					return nil, err
				}
				if err := os.WriteFile(filepath.Join(run.ArtifactRoot(), "source-plan.json"), sourcePlan, 0o600); err != nil {
					return nil, err
				}
				sourcePlanSHA256 = tool.DigestBytes(sourcePlan)
				plan["sourcePlanSHA256"] = sourcePlanSHA256
				plan["caseId"] = execution.Artifact.OfficialOrigin.CaseID
				plan["provider"] = execution.Artifact.OfficialOrigin.AgentType
				if err := tool.WriteJSON(filepath.Join(run.ArtifactRoot(), "official-origin.json"), execution.Artifact.OfficialOrigin); err != nil {
					return nil, err
				}
				for _, connection := range execution.Connections {
					if err := tool.CopyFile(
						filepath.Join(run.ExecutionDir(), "receipts", connection.ID+".origin.json"),
						filepath.Join(run.ArtifactRoot(), "origin", connection.ID+".json"),
					); err != nil {
						return nil, err
					}
				}
			}
			if err := tool.WriteJSON(filepath.Join(run.ArtifactRoot(), "plan.json"), plan); err != nil {
				return nil, err
			}
			planHash, err := tool.FileDigest(filepath.Join(run.ArtifactRoot(), "plan.json"))
			if err != nil {
				return nil, err
			}
			rawHash, err := tool.FileDigest(filepath.Join(run.ArtifactRoot(), "raw", "raw.jsonl"))
			if err != nil {
				return nil, err
			}
			transportHash, err := tool.FileDigest(filepath.Join(run.ArtifactRoot(), "raw", "transport.json"))
			if err != nil {
				return nil, err
			}
			connections := make([]string, 0, len(execution.Connections))
			for _, connection := range execution.Connections {
				connections = append(connections, connection.ID)
			}
			manifestProvenance := execution.Provenance
			if execution.Artifact.OfficialOrigin != nil {
				manifestProvenance = "capture"
			}
			manifest := tool.Object{
				"schemaVersion": 1, "provenance": manifestProvenance, "status": "captured", "captureStatus": "complete",
				"planSHA256": planHash,
				"files":      tool.Object{"raw.jsonl": rawHash, "transport.json": transportHash},
			}
			if sourcePlanSHA256 != "" {
				manifest["sourcePlanSHA256"] = sourcePlanSHA256
			}
			if err := tool.WriteJSON(filepath.Join(run.ArtifactRoot(), "manifest.json"), manifest); err != nil {
				return nil, err
			}
			if err := tool.WriteJSON(filepath.Join(run.ArtifactRoot(), "report.json"), tool.Object{
				"schemaVersion": 1, "status": "captured", "captureStatus": "complete",
			}); err != nil {
				return nil, err
			}
			artifact := execution.Artifact
			artifact.Kind, artifact.Action = "capture", "record"
			artifact.Provenance = execution.Provenance
			artifact.Path = run.ArtifactRoot()
			artifact.Connections = connections
			artifact.PlanSHA256 = planHash
			artifact.ManifestSHA256, err = tool.FileDigest(filepath.Join(run.ArtifactRoot(), "manifest.json"))
			if err != nil {
				return nil, err
			}
			artifact.RecordingSHA256 = rawHash
			return &artifact, nil
		},
	}
}

func recordTransactionRequest(fixtureDir string, resultFD int) RecordRequest {
	return RecordRequest{
		FixtureDir: fixtureDir,
		Connection: "main",
		Args:       []string{"--fixture-dir", fixtureDir, "--cmd", "synthetic", "--"},
		Timeout:    time.Second,
		Target:     "synthetic-target",
		ResultFD:   resultFD,
	}
}

func runRecordTransaction(ctx context.Context, request RecordRequest, policy RecordPolicy) error {
	_, err := RunRecord(ctx, request, policy)
	return err
}

func assertRecordLockAvailable(t *testing.T, fixtureDir string) {
	t.Helper()
	lock, err := actionLock(fixtureDir, true)
	require.NoError(t, err, "record transaction retained the action lock")
	require.NoError(t, lock.Close())
}

type currentRecordingSnapshot struct {
	current   []byte
	materials []byte
}

func snapshotCurrentRecording(t *testing.T, fixtureDir string) currentRecordingSnapshot {
	t.Helper()
	current, err := os.ReadFile(filepath.Join(fixtureDir, "current.json"))
	require.NoError(t, err)
	materials, err := os.ReadFile(MaterialIndexPath(fixtureDir))
	require.NoError(t, err)
	return currentRecordingSnapshot{current: current, materials: materials}
}

func (s currentRecordingSnapshot) requireUnchanged(t *testing.T, fixtureDir string) {
	t.Helper()
	current, err := os.ReadFile(filepath.Join(fixtureDir, "current.json"))
	require.NoError(t, err)
	require.Equal(t, s.current, current)
	materials, err := os.ReadFile(MaterialIndexPath(fixtureDir))
	require.NoError(t, err)
	require.Equal(t, s.materials, materials)
}

type mockPolicyFunc func(context.Context, MockContext) error

func (p mockPolicyFunc) Replay(ctx context.Context, run MockContext) error {
	err := p(ctx, run)
	if receiptErr := writeMockPolicyReceipt(run, err); receiptErr != nil {
		return errors.Join(err, receiptErr)
	}
	return err
}

func writeMockPolicyReceipt(run MockContext, replayErr error) error {
	path := run.ConnectionReceipt()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	artifact := run.Artifact()
	connectionPath, err := connectionRecordingPath(artifact.Path, run.Connection())
	if err != nil {
		return err
	}
	recordingSHA256, err := tool.FileDigest(connectionPath)
	if err != nil {
		return err
	}
	frames, err := recordingFrameCount(connectionPath, run.Fixture().AgentType)
	if err != nil {
		return err
	}
	transport := ""
	for _, connection := range run.Execution().Connections {
		if connection.ID == run.Connection() {
			transport = connection.Transport
			break
		}
	}
	receipt := tool.Object{
		"schemaVersion":   2,
		"materialId":      run.Artifact().ID,
		"executionId":     run.Execution().ExecutionID,
		"connectionId":    run.Connection(),
		"version":         1,
		"status":          "failed",
		"peer":            "test mock policy",
		"transport":       transport,
		"provider":        run.Fixture().AgentType,
		"recording":       run.MaterialReference(),
		"planSHA256":      artifact.PlanSHA256,
		"recordingSHA256": recordingSHA256,
		"frames":          frames,
		"nativeLaunched":  false,
		"fullConsumption": replayErr == nil,
		"clientEOF":       replayErr == nil,
		"cleanupComplete": true,
	}
	if replayErr == nil {
		receipt["status"] = "passed"
	} else {
		receipt["error"] = replayErr.Error()
		cause := replayErr
		if FailureClassOf(cause) == "" {
			cause = ClassifyFailure(FailureClassInternal, cause)
		}
		receipt["failureClass"] = string(FailureClassOf(cause))
	}
	return tool.WriteJSON(path, receipt)
}

func prepareMockTransactionFixture(t *testing.T, caseID string) string {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	config := filepath.Join(root, "config")
	require.NoError(t, os.MkdirAll(home, 0o700))
	require.NoError(t, os.MkdirAll(config, 0o700))
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", config)
	fixtureDir := filepath.Join(root, "fixture")
	_, err := Prepare(PrepareOptions{FixtureDir: fixtureDir, Agent: "codex", Case: caseID})
	require.NoError(t, err)
	return fixtureDir
}
