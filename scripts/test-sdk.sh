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
        -simulation.provider=*|-simulation.case=*|-simulation.variant=*)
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

# The provider roots primarily run component integration. Keep these local
# contracts in the same package for private projection, ledger and config state.
agent_claude_components=(./agent/claude
  TestStableErrorReasons TestConfigIsCopiedAndNativeOptionsTargetResume
  TestZeroEnvironmentInherits TestNativeOptionsDisableQuestionsOnlyWhenRequested
  TestFormAnswersValidatesNativeQuestionShapes TestAnswerTerminalOutcomePreservesTerminalMapping
  TestEmbeddedStartupDeclarationKeepsFullSDKFeatureOptions
  TestInjectDoesNotWriteDuringOverlappingInput TestInjectInFlightDoesNotAdmitQuery
  TestInjectVersionBoundary TestClaudeInteractionSettlementPrecedence
  TestUnknownStateClearsPreviousStateAndRemainsActive TestStartOrSteerRefusesConcurrentWrite
  TestUnknownWritePreservesNativeState
  TestRelationshipObservationBecomesDiagnosticGap TestForwardingNotConfirmedRemainsDiagnosticGap
  TestUserMessageTextBlocksRemainOneContentArray TestMixedUserContentIsUnsupported
  TestMixedUserContentReportsUnsupportedBlockWithoutDroppingText TestSuccessfulResultReportsAttachmentTotals
  TestResultUsageFiltersCountAndCostIndependently TestDecodeContextSummary
  TestAbortedAssistantFrameBecomesGap TestVisibleBlockTextDistinguishesLegalEmptyFromMalformed
  TestMalformedAssistantBlockBecomesGap TestEmptyAssistantBlockCompletesWithoutEvent
  TestNewResponseReleasesPreviousBlockState TestDeclaredChildIdentityKeepsMainResponseLane
  TestZeroLengthAssistantTextDoesNotCreateEvent TestSemanticSystemNotificationBecomesUnsupportedNativeEvent
  TestChildFramesDoNotSettleMainUsage TestPermissionStateEventDoesNotAliasSession
)
agent_codex_components=(./agent/codex
  TestStableErrorReasons TestNativeOperationErrorPreservesOutcomeAndRejection
  TestNewCopiesNestedStdioConfiguration TestInitializeCapabilitiesDefaultExperimentalAPI
  TestSupportsAgentQuestionsHonorsExperimentalAPIFalse TestConfirmedInteractionThreadRequiresSessionTree
  TestInjectDoesNotWriteDuringOverlappingInput TestInjectInFlightDoesNotAdmitQueryOrEstablishTurnOwnership
  TestInteractionSettlementWaitsForAdmittedAnswer
  TestInteractionSettlementPreservesUnknownAnswerOutcome
  TestSessionStatusBackgroundQueue TestInjectAfterUnknownSubmitPreservesLateTurn
  TestStartOrSteerRefusesLocalConcurrentWrite TestStartOrSteerClosedSessionRemainsAnError
  TestCodexTurnInputNotAppliedRequiresDefinitiveResponse TestCodexTurnInputNotAppliedRecognizesStructuredTurnError
  TestFinishedTurnNeedsNativeStart TestNewerTurnSurvivesStaleCompletion
  TestLateSubmitResponsePreservesNewerExternalTurn TestUnknownWriteKeepsWorkUnsettled
  TestLateCompletionPreservesUnknownSubmission TestWriteFailureDoesNotRearmAfterTurnEvidence
  TestNativeEvidenceClearsUnknownWrite TestWriteOutcomeUnknownClassification
  TestFinishedTurnsRejectStaleWithoutBlockingFreshWork
)
# The native roots keep their in-process transport/peer tests. These codec,
# argument, local handle and staging limit checks belong to components.
client_claude_components=(./client/claude
  TestChildDetailForwardedMetadataSchema TestChildDetailContextManagementPlaceholder
  TestTraceContextValidate TestCallbackFreeOptionsRoundTrip TestMessageCodecAliases TestPermissionDataAliases
  TestSubagentEnvelopeNullAbsentAndTypedEdits TestTaskLineageFieldsLosslessNullAbsentEdits
  TestSessionStateAndBackgroundSnapshotCodec TestPermissionZeroHandleCannotAnswer
  TestNativeArgsSessionPermissions TestExternalMCPStdioInitializeTransport TestExternalMCPRemoteInitializeTransportAndStrictOption
  TestExternalMCPRejectsInvalidConfigurationBeforeLaunch
  TestExternalMCPValidationDoesNotExposeSecretValues TestAppendSystemPromptArguments
  TestDisallowedToolsUseNativeOption TestDisallowedToolsOmittedWhenEmpty
  TestPrepareIndependentConfigHomeConcurrent TestPrepareIndependentConfigHomeMissingSource
  TestPrepareIndependentConfigHomeUsesUserHomeFallback TestPrepareIndependentConfigHomeRejectsLinkedAndNonRegularInput
  TestPrepareIndependentConfigHomeRollsBackRejectingMalformedSettings
  TestResumeStagingRejectsExcessEventsAndBytes
)
client_codex_components=(./client/codex
  TestLineFrameReadContract TestLineFrameWriteContract TestPublicAPIConfiguration
  TestCodexIndependentConfigHome TestCodexConfigHomeWriteFailurePeer
  TestTraceContextHelpers
)
# The simulation harness stays in component integration. The system scenarios
# share its private peer and receipt fixtures and the gate has its own timeout.
simulation_gate=TestSimulationGate
simulation_case=TestSimulationCase
simulation_system=(./tests/simulation
  "$simulation_case" TestAdoptedMaterialsRunCurrentSDKAndRetainFailures TestPiAdmissionReplaysControlledConnections
  TestCodexRemoteCaseRunsDeclaredMainAndProbe TestSDKRequestUsesLibraryOwnedStdio
  TestSourceSuppressPolicyStillRunsAndComparesBothPolicies TestSelectedRunsRetainProcessAndFinishFailures
)
simulation_components=(./tests/simulation
  TestAdmissionMatrixMatchesSharedPolicy TestNativeLifecycle TestNativeResumeEffort TestRegressionEvidence TestCommittedBehaviorSurvivesAdmissionChanges
  TestReplayRegressionRequiresCurrentSDKExecution TestCoverageSeparatesAdmissionAndCapabilityResults
  TestCoverageRequiresExactBuiltinMaterialIdentity TestReadHistoricalCoveragePreservesResultsWithoutQualifyingRelease
  TestProviderAssertionSidecarSelectsExactBehavior TestAdmissionSlotsCarryExactCurrentWaiverPolicy
  TestAdmissionWaiverPreservesExecutionFactsAndCounts TestAdmissionWaiverKeepsBaselineRealGapBlocked
  TestWaivedOnlyAdmissionCanPassPolicyGate TestPlannedWaiverStopsOnEvidenceIndexError
  TestWaiverDoesNotOverrideCandidateMaterialEvidence TestOrdinaryAdmissionRowWithErrorCannotPassGate
  TestCoverageReadbackRecomputesAndRejectsUnsupportedWaivers
)
simulation_exceptions=("${simulation_system[@]}" "$simulation_gate" "${simulation_components[@]:1}")

go_components() {
  offline_check_test_selection "${agent_claude_components[@]}" "${agent_codex_components[@]}" \
    "${client_claude_components[@]}" "${client_codex_components[@]}" "${simulation_components[@]}"
  offline_go_test "$offline_test_timeout" ./agent
  offline_go_test "$offline_test_timeout" ./agent/internal/... ./client/internal/... \
    ./client/antigravity ./client/claude/types ./client/codex/types ./internal/confighome ./internal/queue ./internal/uuidv4 ./tests/simulation/driver
  offline_go_test "$offline_test_timeout" ./mcp ./processenv
  offline_go_test_selected "$offline_test_timeout" -run "${simulation_components[@]}"
  offline_go_test_selected "$offline_test_timeout" -run "${agent_claude_components[@]}"
  offline_go_test_selected "$offline_test_timeout" -run "${agent_codex_components[@]}"
  offline_go_test "$offline_test_timeout" ./agent/pi/tests/component/... ./client/codex/tests/component/...
  offline_go_test_selected "$offline_test_timeout" -run "${client_claude_components[@]}"
  offline_go_test_selected "$offline_test_timeout" -run "${client_codex_components[@]}"
}

go_component_integration() {
  offline_check_test_selection "${agent_claude_components[@]}" "${agent_codex_components[@]}" \
    "${client_claude_components[@]}" "${client_codex_components[@]}" "${simulation_exceptions[@]}"
  offline_go_test_selected "$offline_test_timeout" -skip "${agent_claude_components[@]}"
  offline_go_test_selected "$offline_test_timeout" -skip "${agent_codex_components[@]}"
  offline_go_test "$offline_test_timeout" ./agent/antigravity ./agent/pi ./agent/pi/tests/componentintegration/...
  offline_go_test "$offline_test_timeout" ./agent/opencode ./client/opencode
  offline_go_test_selected "$offline_test_timeout" -skip "${client_claude_components[@]}"
  offline_go_test_selected "$offline_test_timeout" -skip "${client_codex_components[@]}"
  offline_go_test "$offline_test_timeout" ./agent/claude/tests/componentintegration/... ./agent/codex/tests/componentintegration/...
  offline_go_test "$offline_test_timeout" ./client/claude/tests/componentintegration/...
  offline_go_test "$offline_test_timeout" ./client/codex/tests/componentintegration/...
  offline_go_test "$offline_test_timeout" ./agent/codex/tests/e2e
  offline_go_test "$offline_test_timeout" ./client/pi ./client/claude/tests ./client/codex/tests \
    ./agent/pi/tests/simulation ./client/claude/tests/simulation ./client/codex/tests/simulation \
    ./internal/testsupport/... ./tests/gates
  # Native SDK CloseInput/Done/Close and typed peer EOF/error propagation.
  offline_go_test "$offline_test_timeout" ./client/tests/componentintegration/...
  # Retain the live gate contract tests and their default opt-in skips.
  offline_go_test "$offline_test_timeout" ./agent/opencode/tests/e2e ./client/opencode/tests/e2e
  offline_go_test "$offline_test_timeout" ./agent/claude/tests/e2e ./agent/pi/tests/e2e \
    ./client/claude/tests/e2e ./client/codex/tests/e2e ./client/pi/tests/e2e
  offline_go_test_selected "$offline_test_timeout" -skip "${simulation_exceptions[@]}"
}

go_system() {
  offline_check_test_selection "${simulation_exceptions[@]}"
  offline_go_test "$offline_test_timeout" ./agent/tests ./client/tests
  offline_go_test "$offline_test_timeout" ./agent/pi/tests/system/...
  offline_go_test "$offline_test_timeout" ./agent/examples/... ./client/claude/examples/... ./client/codex/examples/...
  offline_go_test_selected "$offline_test_timeout" -run "${simulation_system[@]}"

  local example
  for example in agent/examples/*-offline client/{claude,codex}/examples/*-offline; do
    printf 'go run ./%s\n' "$example"
    "$offline_go" run "${offline_go_flags[@]}" "./$example"
  done
  offline_go_test_selected 600s -run ./tests/simulation "$simulation_gate"
}

case "$layer" in
  component) go_components ;;
  component-integration) go_component_integration ;;
  system) go_system ;;
  simulation|case)
    scenario=$simulation_gate
    if [[ "$layer" == case ]]; then scenario=$simulation_case; fi
    offline_check_test_selection ./tests/simulation "$scenario"
    offline_go_test 600s -run "^${scenario}$" ./tests/simulation "$@"
    ;;
esac
