#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/offline-test.sh
python=${PYTHON:-python3}

case "${1:-}" in
  quality)
    bash scripts/check-boundaries.sh
    bash scripts/check-removed-cli-surfaces.sh
    "$offline_go" run -tags builtin_generate ./cmd/agent-replay --check
    "$offline_go" mod verify
    "$python" -m unittest discover -s client/codex/scripts -p 'test_ci_checks.py' -v
    "$python" client/codex/docs/protocol/verify_inventory.py
    (cd client/codex && bash scripts/check_generated.sh)
    "$offline_go" vet ./...
    ;;
  replay)
    exec "$python" -m unittest discover -s tests/replay/build -v
    ;;
  build)
    if [[ -f .git ]]; then
      exec bash scripts/replay/with-build-checkout.sh bash scripts/check-source.sh build
    fi
    "$offline_go" build ./...
    ;;
  *)
    echo 'usage: bash scripts/check-source.sh {quality|replay|build}' >&2
    exit 2
    ;;
esac
