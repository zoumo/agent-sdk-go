#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

source scripts/test-timing.sh

if [[ ${1:-} != --run ]]; then
  layer=${1:-}
  if (( $# > 0 )); then shift; fi
  mode=${AGENT_SDK_TEST_MODE:-normal}
  case "$layer" in
    all)
      if (( $# != 0 )); then
        echo 'sdk:test does not accept test filters or arguments' >&2
        exit 2
      fi
      for layer in component component-integration system; do
        bash scripts/test-sdk.sh "$layer"
      done
      ;;
    component|component-integration|system)
      timed_test sdk "$layer" layer "sdk:test:$layer" "$mode" bash scripts/test-sdk.sh --run "$layer" "$@"
      ;;
    simulation|case)
      timed_test sdk system scenario "sdk:test:system:$layer" "$mode" bash scripts/test-sdk.sh --run "$layer" "$@"
      ;;
    *)
      echo 'usage: bash scripts/test-sdk.sh {all|component|component-integration|system|simulation|case}' >&2
      exit 2
      ;;
  esac
  exit
fi
shift
layer=${1:-}
if (( $# > 0 )); then shift; fi
case "$layer" in
  component|component-integration|system)
    if (( $# != 0 )); then
      printf 'SDK %s does not accept test filters or arguments.\n' "$layer" >&2
      exit 2
    fi
    ;;
  simulation|case)
    # Allow simulation arguments without letting callers change the Go test selection.
    for option in "$@"; do
      case "$option" in
        -simulation.output=*|-simulation.jobs=*|-simulation.timeout=*|-simulation.recording=*) continue ;;
        -simulation.provider=*|-simulation.case=*)
          if [[ "$layer" == case ]]; then continue; fi
          ;;
      esac
      printf 'Unexpected SDK %s argument: %s (expected -simulation.NAME=VALUE)\n' "$layer" "$option" >&2
      exit 2
    done
    ;;
esac

# Keep archives in the caller's checkout when identity checks need a clone.
if [[ "$layer" != component ]]; then
  archive_root=${SDK_SIMULATION_ARCHIVE_ROOT:-.artifacts/simulation/gates}
  if [[ "$archive_root" != /* ]]; then archive_root="$PWD/$archive_root"; fi
  export SDK_SIMULATION_ARCHIVE_ROOT="$archive_root"
  if [[ -f .git ]]; then
    exec bash scripts/replay/with-build-checkout.sh bash scripts/test-sdk.sh --run "$layer" "$@"
  fi
fi
source scripts/offline-test.sh
printf 'SDK %s (%s)\n' "$layer" "$offline_test_mode"

agent_claude_components=(
  TestStableErrorReasons TestConfigIsCopiedAndNativeOptionsTargetResume
  TestNilEnvironmentStaysNil TestNativeOptionsDisableQuestionsOnlyWhenRequested
  TestFormAnswersValidatesNativeQuestionShapes TestAnswerTerminalOutcomePreservesTerminalMapping
  TestInitBufferRejectsExcessEventsAndBytes TestEmbeddedStartupDeclarationKeepsFullSDKFeatureOptions
  TestInjectDoesNotWriteDuringOverlappingOrUnknownInput TestInjectInFlightDoesNotAdmitQuery
  TestInjectVersionBoundary TestClaudeInteractionSettlementPrecedence
  TestUnknownStateClearsPreviousStateAndRemainsActive TestStartOrSteerRefusesConcurrentOrUnknownWrite
  TestKnownNativeStateClearsUnknownWrite TestUnknownWriteRemainsLatchedAfterRunningState
  TestRelationshipObservationBecomesDiagnosticGap TestForwardingNotConfirmedRemainsDiagnosticGap
  TestUserMessageTextBlocksRemainOneContentArray TestMixedUserContentIsUnsupported
  TestMixedUserContentReportsUnsupportedBlockWithoutDroppingText TestMissingContextWindowPreservesUsage
  TestAbortedAssistantFrameBecomesGap TestVisibleBlockTextDistinguishesLegalEmptyFromMalformed
  TestMalformedAssistantBlockBecomesGap TestEmptyAssistantBlockCompletesWithoutEvent
  TestNewResponseReleasesPreviousBlockState TestDeclaredChildIdentityKeepsMainResponseLane
  TestZeroLengthAssistantTextDoesNotCreateEvent TestSemanticSystemNotificationBecomesUnsupportedNativeEvent
  TestChildModelDoesNotChangeMainUsage TestPermissionStateEventDoesNotAliasSession
)
agent_codex_components=(
  TestStableErrorReasons TestNativeOperationErrorPreservesOutcomeAndRejection
  TestNewCopiesNestedStdioConfiguration TestInitializeCapabilitiesDefaultExperimentalAPI
  TestSupportsAgentQuestionsHonorsExperimentalAPIFalse TestConfirmedInteractionThreadRequiresSessionTree
  TestInjectDoesNotWriteDuringOverlappingOrUnknownInput TestInjectInFlightDoesNotAdmitQueryOrEstablishTurnOwnership
  TestInteractionSettlementWaitsForAdmittedAnswer
  TestInteractionSettlementPreservesUnknownAnswerOutcome TestSettledStateEventDoesNotAliasSession
  TestStartOrSteerRefusesLocalConcurrentOrUnknownWrite TestStartOrSteerClosedSessionRemainsAnError
  TestCodexTurnInputNotAppliedRequiresDefinitiveResponse TestCodexTurnInputNotAppliedRecognizesStructuredTurnError
  TestUnknownWriteKeepsWorkUnsettled TestWriteFailureDoesNotRearmAfterTurnEvidence
  TestNativeEvidenceClearsUnknownWrite TestWriteOutcomeUnknownClassification
)
agent_pi_components=(TestSessionMCPRejectsInvalidConfiguration)
client_claude_components=(
  TestChildDetailForwardedMetadataSchema TestChildDetailContextManagementPlaceholder
  TestTraceContextValidate TestCallbackFreeOptionsRoundTrip TestMessageCodecAliases TestPermissionDataAliases
  TestSubagentEnvelopeNullAbsentAndTypedEdits TestTaskLineageFieldsLosslessNullAbsentEdits
  TestSessionStateAndBackgroundSnapshotCodec TestPermissionZeroHandleCannotAnswer
  TestNativeArgsSessionPermissions TestExternalMCPStdioArguments TestExternalMCPRemoteArgumentsAndStrictOption
  TestExternalMCPRejectsInvalidConfigurationBeforeLaunch
  TestExternalMCPValidationDoesNotExposeSecretValues TestAppendSystemPromptArguments
  TestDisallowedToolsUseNativeOption TestDisallowedToolsOmittedWhenEmpty
)
client_codex_components=(
  TestLineFrameReadContract TestLineFrameWriteContract TestPublicAPIConfiguration
  TestTraceContextHelpers
)
# The zero-answer contract shares the request peer fixtures in the provider's
# component-integration package; run the registered identity there.
client_codex_component_integration_components=(TestZeroAnswerHandleFailsLocally)
simulation_system=(
  TestSimulationCase TestAdoptedMaterialsRunCurrentSDKAndRetainFailures
  TestCodexRemoteCaseRunsDeclaredMainAndProbe TestSDKRequestUsesLibraryOwnedStdio
  TestSourceSuppressPolicyStillRunsAndComparesBothPolicies TestSelectedRunsRetainProcessAndFinishFailures
)

# Mixed packages select local contracts by name. The remaining tests exercise
# peers, transport, local resources, or the simulation harness. Examples and
# the named public scenarios run with the system layer.
go_components() {
  offline_go_test "$offline_test_timeout" -run '^Test' ./agent
  offline_go_test "$offline_test_timeout" ./agent/internal/... ./client/internal/... \
    ./client/claude/types ./client/codex/types ./internal/queue ./internal/uuidv4 ./tests/simulation/driver
  # Local MCP file resolution, transport validation and nested-value copying.
  offline_go_test "$offline_test_timeout" -run '^Test' ./mcp
  offline_go_test "$offline_test_timeout" -run "$(offline_test_names "${agent_claude_components[@]}")" ./agent/claude
  offline_go_test "$offline_test_timeout" -run "$(offline_test_names "${agent_codex_components[@]}")" ./agent/codex
  offline_go_test "$offline_test_timeout" -run "$(offline_test_names "${agent_pi_components[@]}")" ./agent/pi
  offline_go_test "$offline_test_timeout" -run "$(offline_test_names "${client_claude_components[@]}")" ./client/claude
  offline_go_test "$offline_test_timeout" -run "$(offline_test_names "${client_codex_components[@]}")" ./client/codex
  offline_go_test "$offline_test_timeout" -run "$(offline_test_names "${client_codex_component_integration_components[@]}")" ./client/codex/tests/componentintegration
}

go_component_integration() {
  offline_go_test "$offline_test_timeout" -skip "$(offline_test_names "${agent_claude_components[@]}")" ./agent/claude
  offline_go_test "$offline_test_timeout" -skip "$(offline_test_names "${agent_codex_components[@]}")" ./agent/codex
  offline_go_test "$offline_test_timeout" -skip "$(offline_test_names "${agent_pi_components[@]}")" ./agent/pi
  offline_go_test "$offline_test_timeout" -run '^Test' -skip "$(offline_test_names "${client_claude_components[@]}")" ./client/claude
  offline_go_test "$offline_test_timeout" -run '^Test' -skip "$(offline_test_names "${client_codex_components[@]}")" ./client/codex
  offline_go_test "$offline_test_timeout" ./agent/claude/tests/componentintegration ./agent/codex/tests/componentintegration
  offline_go_test "$offline_test_timeout" ./client/claude/tests/componentintegration
  offline_go_test "$offline_test_timeout" -skip "$(offline_test_names "${client_codex_component_integration_components[@]}")" ./client/codex/tests/componentintegration
  offline_go_test "$offline_test_timeout" ./client/pi ./client/claude/tests ./client/codex/tests \
    ./agent/pi/tests/simulation ./client/claude/tests/simulation ./client/codex/tests/simulation \
    ./internal/testsupport/... ./tests/gates
  # Native SDK CloseInput/Done/Close and typed peer EOF/error propagation.
  offline_go_test "$offline_test_timeout" ./client/tests/componentintegration/replay
  # Retain the live gate contract tests and their default opt-in skips.
  offline_go_test "$offline_test_timeout" ./agent/claude/tests/e2e ./agent/pi/tests/e2e \
    ./client/claude/tests/e2e ./client/codex/tests/e2e ./client/pi/tests/e2e
  # Mixed simulation package: skip the registered system cases so ordinary
  # component tests stay included automatically.
  offline_go_test "$offline_test_timeout" -skip "$(offline_test_names TestSimulationGate "${simulation_system[@]}")" ./tests/simulation
}

go_system() {
  offline_go_test "$offline_test_timeout" ./agent/tests ./client/tests
  offline_go_test "$offline_test_timeout" ./agent/pi/tests/system
  offline_go_test "$offline_test_timeout" -run '^Example' ./agent ./client/claude ./client/codex
  offline_go_test "$offline_test_timeout" ./client/claude/examples/... ./client/codex/examples/...
  offline_go_test "$offline_test_timeout" -run "$(offline_test_names "${simulation_system[@]}")" ./tests/simulation

  local example
  for example in \
    client/codex/examples/history-query-offline client/codex/examples/observe-subagents-offline \
    client/claude/examples/subagents-offline client/claude/examples/session-messages-offline \
    client/claude/examples/session-metadata-offline; do
    printf 'go run ./%s\n' "$example"
    "$offline_go" run "${offline_go_flags[@]}" "./$example"
  done
}

case "$layer" in
  component) go_components ;;
  component-integration) go_component_integration ;;
  system)
    go_system
    offline_go_test 600s -run '^TestSimulationGate$' ./tests/simulation
    ;;
  simulation) offline_go_test 600s -run '^TestSimulationGate$' ./tests/simulation "$@" ;;
  case) offline_go_test 600s -run '^TestSimulationCase$' ./tests/simulation "$@" ;;
esac
