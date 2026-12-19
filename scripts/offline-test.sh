#!/usr/bin/env bash
# Source this profile only in offline validation commands.
# shellcheck disable=SC2034 # Mode and timeout are used by the sourcing script.
export GOTOOLCHAIN=local GOENV=off GOWORK=off GOPROXY=off GOSUMDB=off
export GOFLAGS="${GOFLAGS:-} -buildvcs=true"
export CODEX_E2E_STDIO=0 CODEX_E2E_INTERACTIONS=0 CODEX_E2E_WEBSOCKET=0
export CODEX_E2E_MODERN_MCP=0
export OPENCODE_LIVE=0 OPENCODE_CONFIG_BIN='' OPENCODE_PROVIDER_BIN=''
export CLAUDE_E2E=0 SDK_REAL_AGENT_E2E=0 PI_E2E_CLI='' AGENT_SDK_TEST_PI_CLI=''
export GORACE=atexit_sleep_ms=0 GOMAXPROCS=2

offline_go=${GO:-go}
offline_test_mode=${AGENT_SDK_TEST_MODE:-normal}
offline_go_flags=(-p=1)
case "$offline_test_mode" in
  normal) offline_test_timeout=180s ;;
  race)
    offline_go_flags+=(-race)
    offline_test_timeout=600s
    ;;
  *)
    printf 'AGENT_SDK_TEST_MODE must be normal or race: %s\n' "$offline_test_mode" >&2
    exit 2
    ;;
esac

# Pass an explicit timeout, followed by Go package and test selectors.
offline_go_test() {
  local timeout=$1
  shift
  "$offline_go" test "${offline_go_flags[@]}" -count=1 -v -timeout="$timeout" "$@"
}

# Check explicit routes against the test files selected by Go in this mode.
offline_check_test_selection() {
  GO="$offline_go" "$offline_go" run -p=1 ./scripts/check-test-selection.go "$offline_test_mode" "$@"
}

# Select or exclude complete top-level tests and retain their subtests.
offline_go_test_selected() {
  local timeout=$1 selector=$2 package=$3 pattern
  shift 3
  if (( $# == 0 )); then
    printf 'Empty test selection for %s\n' "$package" >&2
    return 2
  fi
  local IFS='|'
  pattern="^($*)\$"
  if (( $# == 1 )); then pattern="^$1\$"; fi
  offline_go_test "$timeout" "$selector" "$pattern" "$package"
}
