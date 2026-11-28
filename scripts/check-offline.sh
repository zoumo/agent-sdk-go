#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
# Transitional entry point for callers moving to mise.
task=${1:-all}
if (( $# > 1 )); then
  echo "usage: $0 [all|parallel|checks|quality|test|race|e2e|build]" >&2
  exit 2
fi

test_checks() {
  export AGENT_SDK_TEST_MODE="$1"
  bash scripts/test-sdk.sh all
  bash scripts/test-replay.sh all
}

run_task_lane() {
  local work=$1
  shift
  local failed=0 task

  for task in "$@"; do
    if AGENT_SDK_TESTIFY_BUILD_DIR="$work/$task/simulation" \
      bash "$0" "$task" >"$work/$task.log" 2>&1; then
      printf 'passed\n' >"$work/$task.status"
    else
      printf 'failed\n' >"$work/$task.status"
      failed=1
    fi
  done
  return "$failed"
}

parallel_checks() {
  local parallel_tasks=(test build)
  local serial_tasks=(race)
  local all_tasks=(test race build)
  local work
  work=$(mktemp -d "${TMPDIR:-/tmp}/agent-sdk-offline.XXXXXXXX")
  local failed=0
  local pids=()
  local task pid

  for task in "${parallel_tasks[@]}"; do
    run_task_lane "$work" "$task" &
    pids+=("$!")
  done

  for pid in "${pids[@]}"; do
    if ! wait "$pid"; then
      failed=1
    fi
  done

  for task in "${serial_tasks[@]}"; do
    if ! run_task_lane "$work" "$task"; then
      failed=1
    fi
  done

  for task in "${all_tasks[@]}"; do
    printf '\n===== %s (%s) =====\n' "$task" "$(cat "$work/$task.status")"
    cat "$work/$task.log"
  done
  rm -rf "$work"
  return "$failed"
}

case "$task" in
  all)
    bash scripts/check-source.sh quality
    test_checks normal
    test_checks race
    bash scripts/check-source.sh build
    ;;
  parallel)
    bash scripts/check-source.sh quality
    parallel_checks
    ;;
  checks)
    bash scripts/check-source.sh quality
    test_checks normal
    bash scripts/check-source.sh build
    ;;
  quality)
    bash scripts/check-source.sh quality
    ;;
  test)
    test_checks normal
    ;;
  race)
    test_checks race
    ;;
  e2e)
    AGENT_SDK_TEST_MODE=normal bash scripts/test-sdk.sh simulation
    ;;
  build)
    bash scripts/check-source.sh build
    ;;
  *)
    echo "usage: $0 [all|parallel|checks|quality|test|race|e2e|build]" >&2
    exit 2
    ;;
esac
