#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
source scripts/test-timing.sh
if [[ "${BASH_SOURCE[0]}" != "$0" || "${1:-}" == --run ]]; then
  source scripts/offline-test.sh
fi

# Component contracts stay beside their implementation. In mixed packages the
# exact component list and the exact in-place integration exceptions are
# registered separately; no layer infers ownership from a name complement.
application_components=(
  TestPrepareRejectsInvalidInput TestExportRequiresAbsolutePaths TestRecordRejectsInvalidInput
  TestRecordRequiresStreamsBeforeExecution TestMockRejectsInvalidInput TestMockRequiresStreamsBeforeExecution
)
application_in_place=(
  TestApplicationRecordPreflightOwnsTargetAndFixtureInputs
  TestApplicationMockPreflightSelectsCurrentAndValidatesConnection
)
lifecycle_components=(
  TestFixtureValidateRejectsPriorSchemas TestToolIdentityValidatesExecutableAndEmbeddedUnions
  TestFixtureConnectionIdentityEnforcesDiscriminants TestConnectionDecodeRejectsMixedSchemaFiveFields
  TestDescriptorReadersRejectPriorSchemas TestFixtureRootRelativeReferenceValidation
  TestFixtureReferenceRejectsSymlinkEscape TestFixedLayoutDerivation TestPackageReferencesRejectWrongBaseAndSymlinks
)
lifecycle_in_place=(
  TestBuiltinMaterialPreservesOfficialCaptureOrigin
  TestMockEvidenceExecutionFailureRequiresDiagnostic TestMockEvidenceReadersPreserveProcessCompatibility
  TestMockEvidenceReadersRejectTampering TestMockEvidenceReadersRejectUnreadableFiles
  TestMockPreparationSealsWithExecution
  TestOfficialClaimBeforeNotificationCannotBecomeNoMaterial
  TestOfficialSettlementRecoveryIsExactAndOpenIsReadOnly
  TestPackageAggregateRejectsIdentityAndInventoryTampering
  TestPackageCallerCoordinationCoversHostAfterAgentReturn TestPackageControlRejectsPriorAndUnknownSchemas
  TestPackagePublicationBeforeMoveFailureKeepsOldCurrent
  TestPackagePublicationCleanupFailuresKeepCommittedCurrent
  TestPackagePublicationIndexFailureRecoversFromSealedExecution
  TestPackagePublicationPartialAndLostNotification TestPackageRecordConnectionsCanCaptureConcurrently
  TestPlanAndRecordingRejectIgnoredModelSelection TestPrepareClaudeStartupHistoryUsesPublishedRoute
  TestPreparePublishesOnlyCompleteFixture TestStoppedLaunchAcceptsConfirmedExitWithoutRecheckingPID
)
mock_components=(TestReplayFailureClass TestReplayOutcomeDeadlineAuthorityPreservesCauses TestReplayTimeoutPolicy)
mock_in_place=(
  TestMockPhaseRejectsInvalidSources TestMockRejectsUnsupportedSourceFormat
  TestReplayOutcomePreservesFactsAndReceipt TestReplayOutcomeReceiptCloseFailure
  TestReplayOutcomeReceiptWriteFailurePreservesCause
)
official_components=(
  TestVerifyRejectsMissingFixture TestOfficialBusinessEvidenceRequiresExactCompleteSDKSuccess
  TestDriverRuntimeSeparatesAttemptLocations TestDriverRuntimeRejectsUnknownOrIncompleteConfiguration
  TestRunDriverRejectsRuntimeBeforeCreatingAttemptRoot
)
official_in_place=(
  TestCollectPeerReferencesPreservesFailuresAndOneExecution
  TestReadPeerReferenceAcceptsCompleteEvidence TestReadPeerReferenceBindsEveryNotificationField
  TestReadPeerReferenceRejectsInvalidNotificationFraming
  TestReadPeerReferenceRequiresExactDescriptorAndDurableResult
  TestReadPeerReferenceRequiresMatchingDescriptorIdentityAndValidator
  TestReadPeerReferenceRequiresOneDeclaredConnection TestReadPeerReferenceRequiresSettledProcess
  TestRecordedWorkspaceUsesSealedIdentityWithoutOpeningOldOverlay
)
library_system=(
  TestLibraryPrepareOpenExportWithoutCLI TestLibraryExportReprepareAfterDeletingOriginalSources
  TestLibraryRecordWithoutCLI TestLibraryRemoteRecordWithoutCLI TestLibraryPiRecordMockExport
  TestLibraryMockWithoutCLI TestLibraryStartMockAgentFullConsumptionAndReport ExampleFixture_ExecutionReport
)

go_components() {
  printf 'Replay component (%s)\n' "$offline_test_mode"
  offline_go_test "$offline_test_timeout" ./internal/replay/... ./replay/internal/builtin \
    ./replay/internal/catalog ./replay/internal/corpus ./replay/internal/history ./replay/internal/native \
    ./replay/internal/protocol ./replay/internal/protocol/capture ./replay/internal/protocol/rawjson \
    ./replay/internal/protocol/recording ./replay/internal/protocol/replay ./replay/internal/version
  offline_go_test "$offline_test_timeout" -run "$(offline_test_names "${application_components[@]}")" ./replay/internal/application
  offline_go_test "$offline_test_timeout" -run "$(offline_test_names "${lifecycle_components[@]}")" ./replay/internal/lifecycle
  offline_go_test "$offline_test_timeout" -run "$(offline_test_names "${mock_components[@]}")" ./replay/internal/mock
  offline_go_test "$offline_test_timeout" -run "$(offline_test_names "${official_components[@]}")" ./replay/internal/official
}

go_component_integration() {
  printf 'Replay component integration (%s)\n' "$offline_test_mode"
  offline_go_test "$offline_test_timeout" ./replay/internal/integration/... ./replay/internal/record
  offline_go_test "$offline_test_timeout" -run "$(offline_test_names "${application_in_place[@]}")" ./replay/internal/application
  offline_go_test "$offline_test_timeout" -run "$(offline_test_names "${lifecycle_in_place[@]}")" ./replay/internal/lifecycle
  offline_go_test "$offline_test_timeout" -run "$(offline_test_names "${mock_in_place[@]}")" ./replay/internal/mock
  offline_go_test "$offline_test_timeout" -run "$(offline_test_names "${official_in_place[@]}")" ./replay/internal/official
  offline_go_test "$offline_test_timeout" -skip "$(offline_test_names "${library_system[@]}")" ./replay
  # The CLI and library exchange fixtures, materials, and process receipts.
  offline_go_test "$offline_test_timeout" -skip '^TestCLIArtifactModesAndReleaseSmoke$' ./tests/replay/build
}

go_system() {
  printf 'Replay system (%s)\n' "$offline_test_mode"
  offline_go_test "$offline_test_timeout" -run "$(offline_test_names "${library_system[@]}")" ./replay
  offline_go_test "$offline_test_timeout" -run '^TestCLIArtifactModesAndReleaseSmoke$' ./tests/replay/build
  offline_go_test 15m ./tests/replay/e2e/... ./replay/internal/corpus/conformance
}

check_cli_revision() {
  local identity revision
  identity=$("$offline_go" version -m "$AGENT_REPLAY_BIN")
  revision=$(git rev-parse HEAD)
  if ! awk -v revision="$revision" '
    $1 == "build" && $2 == ("vcs.revision=" revision) { same_revision = 1 }
    $1 == "build" && $2 == "vcs.modified=false" { clean = 1 }
    END { exit !(same_revision && clean) }
  ' <<< "$identity"; then
    printf 'Replay CLI must come from clean source at %s\n%s\n' "$revision" "$identity" >&2
    return 2
  fi
  printf '%s\n' "$identity"
}

run_with_normal_cli() {
  local layer=$1 race_cli=$2
  check_cli_revision
  export AGENT_REPLAY_NORMAL_BIN="$AGENT_REPLAY_BIN"

  if [[ "$layer" != system ]]; then go_component_integration; fi
  if [[ "$layer" == component-integration ]]; then return; fi
  if [[ "$offline_test_mode" == normal ]]; then
    go_system
  else
    AGENT_REPLAY_BIN="$race_cli" bash scripts/replay/with-agent-replay.sh --race bash -c '
      source scripts/test-replay.sh
      check_cli_revision
      export AGENT_REPLAY_RACE_BIN="$AGENT_REPLAY_BIN"
      go_system
    '
  fi
}

# The aggregate builds each CLI configuration once and owns its lifetime.
# A layer invoked by itself keeps its complete preparation and cleanup inside
# the layer timer.
prepare_cli() {
  local configuration=$1 override=$2 output=$3
  local options=()
  if [[ "$configuration" == race ]]; then options+=(--race); fi
  if [[ -z "$override" ]]; then options+=(--build-output "$output"); fi
  AGENT_REPLAY_BIN="$override" timed_test replay - preparation "replay:test:cli:$configuration" "$offline_test_mode" \
    bash scripts/replay/with-agent-replay.sh "${options[@]}" bash -c '
      source scripts/test-replay.sh
      check_cli_revision
    '
}

run_all() {
  timed_test replay component layer replay:test:component "$offline_test_mode" bash scripts/test-replay.sh --run component
  cli_directory=$(mktemp -d "${TMPDIR:-/tmp}/agent-replay.XXXXXXXX")
  trap 'rm -rf "$cli_directory"' EXIT

  local normal_override=$1 race_override=$2
  local normal_cli=${normal_override:-"$cli_directory/normal"} race_cli=$race_override
  prepare_cli normal "$normal_override" "$normal_cli"
  AGENT_REPLAY_BIN="$normal_cli" AGENT_REPLAY_NORMAL_BIN="$normal_cli" \
    timed_test replay component-integration layer replay:test:component-integration "$offline_test_mode" \
    bash scripts/test-replay.sh --run component-integration

  if [[ "$offline_test_mode" == race ]]; then
    race_cli=${race_cli:-"$cli_directory/race"}
    prepare_cli race "$race_override" "$race_cli"
  fi
  AGENT_REPLAY_BIN="" AGENT_REPLAY_NORMAL_BIN="$normal_cli" AGENT_REPLAY_RACE_BIN="$race_cli" \
    timed_test replay system layer replay:test:system "$offline_test_mode" bash scripts/test-replay.sh --run system
}

run_layer() {
  # Embedded library fixtures require Go to stamp the clean source revision.
  if [[ "$1" != component && -f .git ]]; then
    exec bash scripts/replay/with-build-checkout.sh bash scripts/test-replay.sh --run "$1"
  fi
  if [[ "$1" == component ]]; then go_components; return; fi

  local normal_cli=${AGENT_REPLAY_BIN:-${AGENT_REPLAY_NORMAL_BIN:-}} race_cli=${AGENT_REPLAY_RACE_BIN:-}
  if [[ "$offline_test_mode" == race ]]; then
    # Parity checks deliberately use the ordinary executable in either mode.
    normal_cli=${AGENT_REPLAY_NORMAL_BIN:-}
    race_cli=${AGENT_REPLAY_BIN:-$race_cli}
  fi
  if [[ "$1" == all ]]; then
    run_all "$normal_cli" "$race_cli"
    return
  fi
  AGENT_REPLAY_BIN="$normal_cli" bash scripts/replay/with-agent-replay.sh bash -c '
    source scripts/test-replay.sh
    run_with_normal_cli "$@"
  ' bash "$1" "$race_cli"
}

main() {
  if [[ ${1:-} == --run ]]; then
    if (( $# != 2 )); then
      echo 'Replay test tasks do not accept test filters or arguments' >&2
      return 2
    fi
    run_layer "$2"
    return
  fi
  local layer=${1:-} mode=${AGENT_SDK_TEST_MODE:-normal}
  case "$layer" in
    component|component-integration|system)
      timed_test replay "$layer" layer "replay:test:$layer" "$mode" bash scripts/test-replay.sh --run "$@"
      ;;
    all)
      timed_test replay - aggregate replay:test "$mode" bash scripts/test-replay.sh --run "$@"
      ;;
    *)
      echo 'usage: bash scripts/test-replay.sh {component|component-integration|system|all}' >&2
      return 2
      ;;
  esac
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
  main "$@"
fi
