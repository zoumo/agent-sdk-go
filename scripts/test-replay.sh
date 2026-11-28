#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
source scripts/offline-test.sh

# In mixed packages, select local contracts by name and leave their complement
# to component integration. Keep all subtests of each selected test or suite.
application_components=(
  TestPrepareRejectsInvalidInput TestExportRequiresAbsolutePaths TestRecordRejectsInvalidInput
  TestRecordRequiresStreamsBeforeExecution TestMockRejectsInvalidInput TestMockRequiresStreamsBeforeExecution
)
lifecycle_components=(
  TestFixtureValidateRejectsPriorSchemas TestToolIdentityValidatesExecutableAndEmbeddedUnions
  TestFixtureConnectionIdentityEnforcesDiscriminants TestConnectionDecodeRejectsMixedSchemaFiveFields
  TestDescriptorReadersRejectPriorSchemas TestFixtureRootRelativeReferenceValidation
  TestFixtureReferenceRejectsSymlinkEscape TestFixedLayoutDerivation TestPackageReferencesRejectWrongBaseAndSymlinks
)
mock_components=(TestReplayFailureClass TestReplayOutcomeDeadlineAuthorityPreservesCauses TestReplayTimeoutPolicy)
replay_components=(
  TestCodexDuplexAndRawResponses TestCodexStrictFailures TestClaudeDuplexCancellationAndPayloadPreservation
  TestClaudeStrictFailures TestFullObjectMatchingAndNumberLexemes TestCodexTestControls
  TestTransportLimitsAndCompletionErrors TestPiRPCRebindsOnlyCommandIDs TestPiRPCRejectsInvalidContinuation
  TestPiRPCRemapsBashEventsAndReplaysTimedDialog TestPiRPCAllowsIDReuseAfterResponse
)
capture_components=(
  TestRunRejectsInvalidConfigurationWithoutCreatingOutput TestRawArtifactWriteFailureRetainsFailedEvidence
  TestNativeWaitCanJoinAtCleanupDeadline
)
official_components=(
  TestVerifyRejectsMissingFixture TestOfficialBusinessEvidenceRequiresExactCompleteSDKSuccess
  TestDriverRuntimeSeparatesAttemptLocations TestDriverRuntimeRejectsUnknownOrIncompleteConfiguration
  TestRunDriverRejectsRuntimeBeforeCreatingAttemptRoot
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
    ./replay/internal/protocol ./replay/internal/protocol/rawjson ./replay/internal/protocol/recording \
    ./replay/internal/version
  offline_go_test "$offline_test_timeout" -run "$(offline_test_names "${application_components[@]}")" ./replay/internal/application
  offline_go_test "$offline_test_timeout" -run "$(offline_test_names "${lifecycle_components[@]}")" ./replay/internal/lifecycle
  offline_go_test "$offline_test_timeout" -run "$(offline_test_names "${mock_components[@]}")" ./replay/internal/mock
  offline_go_test "$offline_test_timeout" -run "$(offline_test_names "${replay_components[@]}")" ./replay/internal/protocol/replay
  offline_go_test "$offline_test_timeout" -run "$(offline_test_names "${capture_components[@]}")" ./replay/internal/protocol/capture
  offline_go_test "$offline_test_timeout" -run "$(offline_test_names "${official_components[@]}")" ./replay/internal/official
}

go_component_integration() {
  printf 'Replay component integration (%s)\n' "$offline_test_mode"
  offline_go_test "$offline_test_timeout" ./replay/internal/integration/... ./replay/internal/record
  offline_go_test "$offline_test_timeout" -skip "$(offline_test_names "${application_components[@]}")" ./replay/internal/application
  offline_go_test "$offline_test_timeout" -skip "$(offline_test_names "${lifecycle_components[@]}")" ./replay/internal/lifecycle
  offline_go_test "$offline_test_timeout" -skip "$(offline_test_names "${mock_components[@]}")" ./replay/internal/mock
  offline_go_test "$offline_test_timeout" -skip "$(offline_test_names "${replay_components[@]}")" ./replay/internal/protocol/replay
  offline_go_test "$offline_test_timeout" -skip "$(offline_test_names "${capture_components[@]}")" ./replay/internal/protocol/capture
  offline_go_test "$offline_test_timeout" -skip "$(offline_test_names "${official_components[@]}")" ./replay/internal/official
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

main() {
  if [[ $# != 1 ]]; then
    echo 'usage: bash scripts/test-replay.sh {component|component-integration|system|all}' >&2
    return 2
  fi
  case "$1" in
    component) go_components; return ;;
    component-integration|system|all) ;;
    *)
      printf 'Unknown Replay test layer: %s\n' "$1" >&2
      return 2
      ;;
  esac
  # Embedded library fixtures require Go to stamp the clean source revision.
  if [[ -f .git ]]; then
    exec bash scripts/replay/with-build-checkout.sh bash scripts/test-replay.sh "$1"
  fi

  if [[ "$1" == all ]]; then go_components; fi
  local normal_cli=${AGENT_REPLAY_BIN:-${AGENT_REPLAY_NORMAL_BIN:-}} race_cli=${AGENT_REPLAY_RACE_BIN:-}
  if [[ "$offline_test_mode" == race ]]; then
    # Parity checks deliberately use the ordinary executable in either mode.
    normal_cli=${AGENT_REPLAY_NORMAL_BIN:-}
    race_cli=${AGENT_REPLAY_BIN:-$race_cli}
  fi
  AGENT_REPLAY_BIN="$normal_cli" bash scripts/replay/with-agent-replay.sh bash -c '
    source scripts/test-replay.sh
    run_with_normal_cli "$@"
  ' bash "$1" "$race_cli"
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
  main "$@"
fi
