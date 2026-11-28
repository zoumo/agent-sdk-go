#!/usr/bin/env bash
# Source from a test runner or mise task at the repository root.
timed_test() {
  local product=$1 layer=$2 scope=$3 task=$4 mode=$5 go_version
  shift 5
  go_version=$("${GO:-go}" env GOVERSION 2>/dev/null) || go_version=unknown
  "${PYTHON:-python3}" scripts/test_timing.py run "$product" "$layer" "$scope" "$task" "$mode" "$go_version" -- "$@"
}
