package simulate

import (
	"errors"
	"flag"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/replay"
)

var (
	simulationOutput    = flag.String("simulation.output", "", "New absolute directory for archived simulation evidence")
	simulationRecording = flag.String("simulation.recording", "", "Absolute external capture; cannot fill builtin gate coverage")
	simulationProvider  = flag.String("simulation.provider", "codex", "Provider for TestSimulationCase")
	simulationCase      = flag.String("simulation.case", "conversation.follow-up", "Behavior key or qualified case[variant]")
	simulationVariant   = flag.String("simulation.variant", "", "Variant of the selected behavior")
	simulationJobs      = flag.Int("simulation.jobs", 2, "Concurrent gate cases")
	simulationTimeout   = flag.Duration("simulation.timeout", 30*time.Second, "Per-case deadline")
)

func runSimulationTest(t *testing.T, gateMode bool) (string, error) {
	t.Helper()
	ctx, stop := signal.NotifyContext(t.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	archiveRoot := os.Getenv("SDK_SIMULATION_ARCHIVE_ROOT")
	if archiveRoot == "" {
		archiveRoot = filepath.Join("..", "..", ".artifacts", "simulation", "gates")
	}
	output, err := withSimulationOutput(*simulationOutput, archiveRoot, func(output string) error {
		err := execute(ctx, options{
			Output: output, Driver: driverBinary, Gate: gateMode,
			Provider: *simulationProvider, Case: *simulationCase, Variant: *simulationVariant, Recording: *simulationRecording,
			Jobs: *simulationJobs, Timeout: *simulationTimeout,
		})
		return errors.Join(err, ctx.Err())
	})
	t.Logf("Simulation artifacts: %s", output)
	return output, err
}

func TestSimulationGate(t *testing.T) {
	output, err := runSimulationTest(t, true)
	snapshot, catalogErr := replay.BehaviorCatalog()
	require.NoError(t, catalogErr)
	tool, identityErr := discoverTool()
	require.NoError(t, identityErr)
	expected := newReportContract(snapshot, tool.ModuleRevision, scopeFullMatrix)
	slots, slotErr := acceptanceSlots(snapshot)
	require.NoError(t, slotErr)
	report, reportErr := readCoverageReport(filepath.Join(output, "coverage.json"), expected, slots)
	require.NoError(t, reportErr, "gate error: %v", err)
	t.Logf("Admission: %d/%d passed, %d waived, %d assertion blockers",
		report.Admission.Passed, report.Matrix.AdmissionSlots, report.Admission.Waived, len(report.Admission.Blockers))
	t.Logf("Capabilities: %v", report.CapabilityCounts)
	require.NoError(t, err)
	require.Equal(t, "passed", report.Admission.Status)
	require.Equal(t, report.Matrix.AdmissionSlots, report.Admission.Passed+report.Admission.Waived)
	require.Equal(t, report.Matrix.AdmissionAssertions, report.Admission.AssertionsPassed+report.Admission.AssertionsWaived)
	require.Empty(t, report.Admission.Blockers)
	require.Equal(t, "passed", report.Regression.Status)
	require.Empty(t, report.Regression.Blockers)
}

func TestSimulationCase(t *testing.T) {
	_, err := runSimulationTest(t, false)
	require.NoError(t, err)
}
