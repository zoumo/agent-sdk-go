package lifecycle

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
)

// settleIncompleteRecord runs under the exclusive action lock, after the
// driver group and registered service writers have stopped. Native capture
// and version probes can have separate process groups.
func (r *OfficialRun) settleIncompleteRecord(indexed *IndexExecution, journal tool.Object) error {
	driverState := r.processes["driver"]["state"]
	if (driverState != "stopped" && driverState != "not-started") || indexed.Command != "record" ||
		indexed.ID != journal["executionId"] || indexed.MaterialID != journal["materialId"] ||
		indexed.Publishing != nil || indexed.ArtifactID != "" {
		return errors.New("incomplete record differs from the official run or may have published")
	}
	allConnectionsPending := true
	for _, connection := range indexed.Connections {
		if connection.Status != "pending" {
			allConnectionsPending = false
			break
		}
	}
	if indexed.Status != "open" && (indexed.Status != "running" || !allConnectionsPending) {
		return errors.New("incomplete record differs from the official run or may have published")
	}
	descriptor := filepath.Join(PackageExecutionRoot(r.FixtureDir, indexed.MaterialID, indexed.ID), "execution.json")
	execution, err := ReadExecution(r.FixtureDir, r.Fixture, descriptor)
	if err != nil {
		return err
	}
	hash, err := tool.FileDigest(descriptor)
	if err != nil {
		return err
	}
	origin := execution.Artifact.OfficialOrigin
	if hash != indexed.DescriptorSHA256 || origin == nil || origin.RunID != r.ID ||
		len(indexed.Connections) != len(execution.Connections) {
		return errors.New("incomplete record descriptor differs from the official run")
	}
	current, err := readCurrent(r.FixtureDir, r.Fixture.FixtureID)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if current.MaterialID == indexed.MaterialID {
		return errors.New("incomplete record is already current")
	}

	run := &recordTransaction{lockedTransaction: lockedTransaction{
		transactionContext: *newTransactionContext(r.Fixture, nil, *execution, r.FixtureDir),
	}}
	if err := requireAbsent(filepath.Join(run.dir, "result.json")); err != nil {
		return err
	}
	skipped := 0
	for i, connection := range indexed.Connections {
		if connection.ID != execution.Connections[i].ID {
			return errors.New("incomplete record connections differ from its descriptor")
		}
		switch connection.Status {
		case "pending":
			if err := r.requireUnstartedRecordPeer(run, connection.ID); err != nil {
				return err
			}
			indexed.Connections[i].Status = "not-started"
			skipped++
		case "passed", "failed":
			if err := r.requireStoppedRecordPeer(run, connection, hash); err != nil {
				return err
			}
		default:
			return fmt.Errorf("record peer %s is not settled", connection.ID)
		}
	}
	plan, err := LoadPlan(r.Fixture)
	if err != nil {
		return err
	}
	if skipped == 0 || skipped == len(indexed.Connections) {
		if skipped != len(indexed.Connections) || !corpus.AntigravityOfficialLogin(plan) {
			return errors.New("incomplete record does not have both started and unstarted connections")
		}
	}
	if err := errors.Join(run.restoreFailedRecordSeed(), run.restoreRoutes(),
		scrubExecutionAuthentication(run.fixture, run.overlayRoot, systemKeychainBridgeRequired(run.fixture.AgentType, "record", plan, run.execution.Artifact.OfficialOrigin)),
		removeFileIfExists(filepath.Join(run.overlayRoot, recordTargetFile)),
		removeOfficialLoginScratch(run.fixtureDir, run.execution.ExecutionID, run.overlayRoot, corpus.AntigravityOfficialLogin(plan))); err != nil {
		return err
	}
	indexed.Status, indexed.UpdatedAt = "failed", now()
	if err := sealExecutionOutcome(&run.transactionContext, indexed); err != nil {
		return err
	}
	return updateIndex(r.FixtureDir, func(index *Index) error {
		entry, err := findIndexExecution(index, indexed.ID)
		if err != nil {
			return err
		}
		if entry == nil {
			return errors.New("incomplete record is absent from the index")
		}
		*entry = *indexed
		return nil
	})
}

func (r *OfficialRun) requireUnstartedRecordPeer(run *recordTransaction, id string) error {
	claim, err := connectionClaimPath(run.execution, id)
	if err != nil {
		return err
	}
	for _, path := range []string{
		claim,
		filepath.Join(r.Dir, "peer-"+id+".process.json"),
		filepath.Join(r.Dir, "peer-"+id+".results.jsonl"),
		filepath.Join(r.Dir, "peers", id+".json"),
		filepath.Join(run.dir, "receipts", id+".origin.json"),
		filepath.Join(run.dir, "receipts", id+".result.json"),
		filepath.Join(run.dir, "receipts", id+".native-process.json"),
	} {
		if err := requireAbsent(path); err != nil {
			return fmt.Errorf("record peer %s has unresolved launch evidence: %w", id, err)
		}
	}
	if err := requireStoppedVersionProbe(filepath.Join(run.dir, "receipts", id+".probe.native-process.json")); err != nil {
		return fmt.Errorf("record peer %s has unresolved version probe evidence: %w", id, err)
	}
	return nil
}

func requireStoppedVersionProbe(path string) error {
	var process tool.Object
	err := tool.ReadJSON(path, &process)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	switch process["state"] {
	case "not-started":
		return nil
	case "stopped":
		if processPID(process["pid"]) <= 0 {
			return errors.New("stopped version probe has no process identity")
		}
		return nil
	default:
		return fmt.Errorf("version probe is not confirmed stopped: state %v", process["state"])
	}
}

func (r *OfficialRun) requireStoppedRecordPeer(run *recordTransaction, connection IndexConnection, descriptorHash string) error {
	id := connection.ID
	var peer tool.Object
	if err := tool.ReadJSON(filepath.Join(r.Dir, "peers", id+".json"), &peer); err != nil {
		return err
	}
	running := tool.Obj(peer["running"])
	if peer["started"] != true || peer["reaped"] != true || peer["cleanupComplete"] != true ||
		running["status"] != "running" || running["executionSHA256"] != descriptorHash || running["connectionId"] != id {
		return fmt.Errorf("record peer %s does not prove a stopped launcher for this execution", id)
	}
	receiptDir := filepath.Join(run.dir, "receipts")
	hash, err := tool.FileDigest(filepath.Join(receiptDir, id+".result.json"))
	if err != nil {
		return err
	}
	if hash != tool.Obj(peer["result"])["sha256"] {
		return fmt.Errorf("record peer %s result differs from its launcher evidence", id)
	}
	var final tool.Object
	if err := tool.ReadJSON(filepath.Join(receiptDir, id+".result.json"), &final); err != nil {
		return err
	}
	if (final["status"] != "passed" && final["status"] != "failed") ||
		final["connectionStatus"] != connection.Status || final["publicationCommitted"] != false {
		return fmt.Errorf("record peer %s result does not prove terminal capture without publication", id)
	}
	for _, suffix := range []string{".native-process.json", ".probe.native-process.json"} {
		var process tool.Object
		err := tool.ReadJSON(filepath.Join(receiptDir, id+suffix), &process)
		if os.IsNotExist(err) {
			continue
		}
		if err == nil {
			err = stoppedLaunch(process)
		}
		if err != nil {
			return fmt.Errorf("record peer %s native writer is not confirmed stopped: %w", id, err)
		}
	}
	return nil
}

func requireAbsent(path string) error {
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		if err != nil {
			return err
		}
		return fmt.Errorf("%s already exists", path)
	}
	return nil
}
