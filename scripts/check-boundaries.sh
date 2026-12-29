#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
test "$(find . -name go.mod -not -path './.git/*' | wc -l | tr -d ' ')" = 1
test -z "$(find . \( -name go.work -o -name go.work.sum \) -not -path './.git/*' -print)"
test -z "$(find . -maxdepth 1 -name '*.go' -print)"
module=github.com/zoumo/agent-sdk-go
environment_deps="$module/processenv"
providers=(codex claude pi antigravity opencode)
for shared in client/internal/lineage internal/queue internal/testsupport/mocktest; do
  imports=$(go list -deps -f '{{.ImportPath}}' "./$shared")
  while IFS= read -r dependency; do
    for native in "${providers[@]}"; do
      case "$dependency" in
        "$module"/client/"$native"|"$module"/client/"$native"/*)
          echo "$shared must not import native SDK packages: $dependency" >&2
          exit 1 ;;
      esac
    done
  done <<< "$imports"
done
config_home_deps=$(go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./internal/confighome ./internal/claudeconfig | sed '/^$/d')
test "$config_home_deps" = "$module/internal/confighome"$'\n'"$module/internal/claudeconfig"
for native in codex claude; do
  # Deliberately omit -test: native data packages may use the standard library,
  # shared JSON validation, and the Claude MCP contract. Test libraries belong
  # to tests.
  deps=$(GOPROXY=off GOSUMDB=off go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' "./client/$native/types" | sed '/^$/d')
  case "$native" in
    codex)
      test "$deps" = $'github.com/zoumo/agent-sdk-go/client/internal/strictjson\ngithub.com/zoumo/agent-sdk-go/client/codex/types' ;;
    claude)
      test "$deps" = "$module/client/internal/strictjson"$'\n'"$environment_deps"$'\n'"$module/mcp"$'\n'"$module/client/claude/types" ;;
  esac
done
strictjson_deps=$(GOPROXY=off GOSUMDB=off go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./client/internal/strictjson | sed '/^$/d')
test "$strictjson_deps" = "$module/client/internal/strictjson"
# Process environment and MCP validation only add the SDK value resolver.
processenv_deps=$(GOPROXY=off GOSUMDB=off go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./processenv | sed '/^$/d')
test "$processenv_deps" = "$environment_deps"
mcp_deps=$(GOPROXY=off GOSUMDB=off go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./mcp | sed '/^$/d')
test "$mcp_deps" = "$environment_deps"$'\n'"$module/mcp"
# The optional unified contract is above both native SDKs and must not acquire
# either native package, MASS, or a third-party production dependency.
agent_deps=$(GOPROXY=off GOSUMDB=off go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./agent | sed '/^$/d')
test "$agent_deps" = "$module/internal/tracecontext"$'\n'"$environment_deps"$'\n'"$module/mcp"$'\n'"$module/agent"
# Core admission and leases may use only the public agent contract in
# addition to the standard library. It cannot reach either native SDK or types.
corelease_deps=$(GOPROXY=off GOSUMDB=off go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./agent/internal/corelease | sed '/^$/d')
while IFS= read -r dependency; do
  case "$dependency" in
    github.com/zoumo/agent-sdk-go/internal/tracecontext|\
    github.com/zoumo/agent-sdk-go/agent|\
    github.com/zoumo/agent-sdk-go/processenv|\
    github.com/zoumo/agent-sdk-go/mcp|\
    github.com/zoumo/agent-sdk-go/agent/internal/corelease) ;;
    *)
      echo "unexpected agent/internal/corelease dependency: $dependency" >&2
      exit 1
      ;;
  esac
done <<< "$corelease_deps"
# Session event delivery adds only the reviewed FIFO and its ChannX dependency.
eventstream_deps=$(GOPROXY=off GOSUMDB=off go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./agent/internal/eventstream | sed '/^$/d')
while IFS= read -r dependency; do
  case "$dependency" in
    github.com/zoumo/agent-sdk-go/internal/tracecontext|\
    github.com/zoumo/agent-sdk-go/agent|\
    github.com/zoumo/agent-sdk-go/processenv|\
    github.com/zoumo/agent-sdk-go/mcp|\
    github.com/zoumo/agent-sdk-go/agent/internal/eventstream|\
    github.com/zoumo/agent-sdk-go/internal/queue|\
    github.com/zoumo/channx) ;;
    *)
      echo "unexpected agent/internal/eventstream dependency: $dependency" >&2
      exit 1
      ;;
  esac
done <<< "$eventstream_deps"
# Transitive allowances do not authorize direct imports of carrier or FIFO internals.
for shared in corelease eventstream historyreader interrupt modelcatalog sessionstatus; do
  shared_imports=$(go list -f '{{range .Imports}}{{println .}}{{end}}' "./agent/internal/$shared")
  while IFS= read -r dependency; do
    case "$dependency" in
      github.com/zoumo/agent-sdk-go/agent) ;;
      github.com/zoumo/agent-sdk-go/internal/queue)
        test "$shared" = eventstream ;;
      github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope)
        test "$shared" = historyreader ;;
      github.com/zoumo/agent-sdk-go/agent/internal/corelease)
        test "$shared" = modelcatalog ;;
      *.*)
        echo "unexpected direct agent/internal/$shared dependency: $dependency" >&2
        exit 1
        ;;
    esac
  done <<< "$shared_imports"
done
# Submission tracing shares only the public contract and standard library.
submissiontrace_deps=$(GOPROXY=off GOSUMDB=off go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./agent/internal/submissiontrace | sed '/^$/d')
while IFS= read -r dependency; do
  case "$dependency" in
    github.com/zoumo/agent-sdk-go/internal/tracecontext|\
    github.com/zoumo/agent-sdk-go/agent|\
    github.com/zoumo/agent-sdk-go/processenv|\
    github.com/zoumo/agent-sdk-go/mcp|\
    github.com/zoumo/agent-sdk-go/agent/internal/submissiontrace) ;;
    *)
      echo "unexpected submissiontrace dependency: $dependency" >&2
      exit 1
      ;;
  esac
done <<< "$submissiontrace_deps"
# The shared interaction ledger may use only the public agent contract and the
# reviewed UUID primitive. It never reaches an adapter, native SDK, or registry.
interactionledger_deps=$(GOPROXY=off GOSUMDB=off go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./agent/internal/interactionledger | sed '/^$/d')
while IFS= read -r dependency; do
  case "$dependency" in
    github.com/zoumo/agent-sdk-go/internal/tracecontext|\
    github.com/zoumo/agent-sdk-go/agent|\
    github.com/zoumo/agent-sdk-go/processenv|\
    github.com/zoumo/agent-sdk-go/mcp|\
    github.com/zoumo/agent-sdk-go/agent/internal/interactionledger|\
    github.com/zoumo/agent-sdk-go/internal/uuidv4|github.com/google/uuid) ;;
    *)
      echo "unexpected agent/internal/interactionledger dependency: $dependency" >&2
      exit 1
      ;;
  esac
done <<< "$interactionledger_deps"
# Each adapter may use standard library packages, its own native SDK, the
# adapter-neutral core, and reviewed SDK-internal mechanics. It must not reach
# the other adapter or the other native SDK.
for adapter in "${providers[@]}"; do
  adapter_imports=$(go list -f '{{range .Imports}}{{println .}}{{end}}' "./agent/$adapter")
  while IFS= read -r dependency; do
    case "$dependency" in
      *.*)
        case "$dependency" in
          github.com/zoumo/agent-sdk-go/agent|\
          github.com/zoumo/agent-sdk-go/processenv|\
          github.com/zoumo/agent-sdk-go/mcp|\
          github.com/zoumo/agent-sdk-go/agent/"$adapter"|\
          github.com/zoumo/agent-sdk-go/agent/internal/corelease|\
          github.com/zoumo/agent-sdk-go/agent/internal/discovery|\
          github.com/zoumo/agent-sdk-go/agent/internal/dynamictools|\
          github.com/zoumo/agent-sdk-go/agent/internal/historyreader|\
          github.com/zoumo/agent-sdk-go/agent/internal/modelcatalog|\
          github.com/zoumo/agent-sdk-go/agent/internal/eventstream|\
          github.com/zoumo/agent-sdk-go/agent/internal/submissiontrace|\
          github.com/zoumo/agent-sdk-go/agent/internal/telemetry|\
          github.com/zoumo/agent-sdk-go/agent/internal/interactionledger|\
          github.com/zoumo/agent-sdk-go/agent/internal/interrupt|\
          github.com/zoumo/agent-sdk-go/agent/internal/sessionstatus|\
          github.com/zoumo/agent-sdk-go/client/"$adapter"|\
          github.com/zoumo/agent-sdk-go/client/"$adapter"/types|\
          github.com/zoumo/agent-sdk-go/agent/"$adapter"/internal/*|\
          github.com/zoumo/agent-sdk-go/internal/queue|\
          github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope|\
          github.com/zoumo/agent-sdk-go/internal/uuidv4|\
          go.opentelemetry.io/otel/trace|go.opentelemetry.io/otel/metric) ;;
          github.com/zoumo/agent-sdk-go/internal/claudecontrol|\
          github.com/zoumo/agent-sdk-go/internal/claudestorage)
            test "$adapter" = claude ;;
          github.com/zoumo/agent-sdk-go/internal/codexbridge)
            test "$adapter" = codex ;;
          github.com/zoumo/agent-sdk-go/internal/pirpc)
            test "$adapter" = pi ;;
          github.com/zoumo/agent-sdk-go/internal/antigravitycontrol)
            test "$adapter" = antigravity ;;
          *)
            echo "unexpected agent/$adapter dependency: $dependency" >&2
            exit 1
            ;;
        esac
        ;;
    esac
  done <<< "$adapter_imports"
done
# Only the shared adapter instrumentation may use the rest of the OTel API.
telemetry_imports=$(go list -f '{{range .Imports}}{{println .}}{{end}}' ./agent/internal/telemetry)
while IFS= read -r dependency; do
  case "$dependency" in
    github.com/zoumo/agent-sdk-go/agent|\
    github.com/zoumo/agent-sdk-go/agent/internal/submissiontrace|\
    go.opentelemetry.io/otel|\
    go.opentelemetry.io/otel/attribute|go.opentelemetry.io/otel/codes|\
    go.opentelemetry.io/otel/metric|go.opentelemetry.io/otel/propagation|\
    go.opentelemetry.io/otel/trace) ;;
    *.*)
      echo "unexpected agent/internal/telemetry dependency: $dependency" >&2
      exit 1 ;;
  esac
done <<< "$telemetry_imports"
# Unified event-envelope construction is adapter-only shared mechanics. It must
# not acquire native SDKs or adapter-specific conversion dependencies.
eventenvelope_dependencies=$(GOPROXY=off GOSUMDB=off go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./agent/internal/eventenvelope | sed '/^$/d')
while IFS= read -r dependency; do
  case "$dependency" in
    github.com/zoumo/agent-sdk-go/internal/tracecontext|\
    github.com/zoumo/agent-sdk-go/agent|\
    github.com/zoumo/agent-sdk-go/processenv|\
    github.com/zoumo/agent-sdk-go/mcp|\
    github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope|\
    github.com/zoumo/agent-sdk-go/internal/uuidv4|github.com/google/uuid) ;;
    *)
      echo "unexpected eventenvelope dependency: $dependency" >&2
      exit 1
      ;;
  esac
done <<< "$eventenvelope_dependencies"
# Keep the UUID dependency behind its generator. Imports excludes test files.
uuid_importers=$(go list -f '{{range .Imports}}{{if eq . "github.com/google/uuid"}}{{$.ImportPath}}{{end}}{{end}}' ./... | sed '/^$/d')
if [[ "$uuid_importers" != "$module/internal/uuidv4" ]]; then
  echo "internal/uuidv4 must be the sole production importer of google/uuid" >&2
  exit 1
fi
# Like UUIDs, ChannX must have exactly one direct production importer.
channx_importers=$(go list -f '{{range .Imports}}{{if eq . "github.com/zoumo/channx"}}{{$.ImportPath}}{{end}}{{end}}' ./... | sed '/^$/d')
if [[ "$channx_importers" != "$module/internal/queue" ]]; then
  echo "internal/queue must be the sole production importer of github.com/zoumo/channx" >&2
  exit 1
fi
# No additional non-standard queue dependency may enter through it.
queue_dependencies=$(go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./internal/queue | sed '/^$/d')
while IFS= read -r dependency; do
  case "$dependency" in
    github.com/zoumo/agent-sdk-go/internal/queue|github.com/zoumo/channx) ;;
    *) echo "unexpected shared queue dependency: $dependency" >&2; exit 1 ;;
  esac
done <<< "$queue_dependencies"
# Select SDK production packages. Scenario, example and E2E packages are tooling.
sdk_packages=()
sdk_paths=$(go list -f '{{.ImportPath}}' ./agent/... ./client/... ./mcp)
while IFS= read -r package; do
  case "$package" in
    */tests|*/tests/*|*/examples|*/examples/*) ;;
    *) sdk_packages+=("$package") ;;
  esac
done <<< "$sdk_paths"
sdk_dependencies=$(go list -deps -f '{{.ImportPath}}' "${sdk_packages[@]}")
while IFS= read -r dependency; do
  case "$dependency" in
    "$module"/internal/testsupport|"$module"/internal/testsupport/*|\
      "$module"/tests|"$module"/tests/*|*/tests/simulation|*/tests/simulation/*|\
      "$module"/replay|"$module"/replay/*|"$module"/internal/replay/*|"$module"/cmd/*|"$module"/tools/*|\
      github.com/spf13/*|github.com/inconshreveable/mousetrap|\
      github.com/zoumo/agent-mock*|github.com/zoumo/agent-sdk-testify*|\
      github.com/stretchr/*|go.opentelemetry.io/otel/sdk*|go.opentelemetry.io/otel/exporters*)
      echo "SDK production packages must not depend on test or replay tooling: $dependency" >&2
      exit 1 ;;
    github.com/zoumo/golib|github.com/zoumo/golib/*|github.com/zoumo/channx/*)
      echo "SDK runtime may use only reviewed github.com/zoumo/channx: $dependency" >&2
      exit 1 ;;
  esac
done <<< "$sdk_dependencies"

for native in "${providers[@]}"; do
  for package in "${sdk_packages[@]}"; do
    case "$package" in
      "$module"/client/"$native"|"$module"/client/"$native"/*)
        dependencies=$(go list -deps -f '{{.ImportPath}}' "$package")
        while IFS= read -r dependency; do
          case "$dependency" in
            "$module"/client/"$native"|"$module"/client/"$native"/*|"$module"/client/internal/*) ;;
            github.com/google/uuid)
              # The generated OpenCode client pulls UUID types through oapi-codegen.
              # Reject any other path, including the SDK's internal/uuidv4 helper.
              importers=$(go list -deps -f '{{range .Imports}}{{if eq . "github.com/google/uuid"}}{{$.ImportPath}}{{end}}{{end}}' "$package")
              while IFS= read -r importer; do
                case "$native:$importer" in
                  opencode:github.com/oapi-codegen/runtime|opencode:github.com/oapi-codegen/runtime/types) ;;
                  *) echo "$package must stay independent of $dependency via $importer" >&2; exit 1 ;;
                esac
              done <<< "$importers" ;;
            "$module"/client/*|"$module"/agent|"$module"/agent/*|go.opentelemetry.io/*)
              echo "$package must stay independent of $dependency" >&2
              exit 1 ;;
          esac
        done <<< "$dependencies" ;;
    esac
  done
done

# Both the SDK runner and its test bridge must use Replay's public Go package.
for host in ./internal/testsupport/mocktest ./tests/simulation; do
  imports=$(go list -f '{{range .Imports}}{{println .}}{{end}}' "$host")
  if grep -Eq '^github[.]com/zoumo/(agent-sdk-[t]estify|agent-sdk-go/(replay/|internal/replay/))' <<< "$imports"; then
    echo "$host imports private Replay tooling or the retired external module" >&2
    exit 1
  fi
  if ! grep -Fxq "$module/replay" <<< "$imports"; then
    echo "$host must import the public Replay library" >&2
    exit 1
  fi
done

# The SDK cross-provider EOF handoff reuses the shared bridge and must reach
# Replay only through its public entry point.
eof_host=./client/tests/componentintegration/replay
eof_test_imports=$(go list -test -f '{{range .TestImports}}{{println .}}{{end}}{{range .XTestImports}}{{println .}}{{end}}' "$eof_host")
if grep -Eq '^github[.]com/zoumo/(agent-sdk-[t]estify|agent-sdk-go/(replay/|internal/replay/))' <<< "$eof_test_imports"; then
  echo "$eof_host imports private Replay tooling or the retired external module" >&2
  exit 1
fi
if ! go list -deps -test "$eof_host" | grep -Fxq "$module/replay"; then
  echo "$eof_host must reach the public Replay library through its shared bridge" >&2
  exit 1
fi

python3 - "${providers[@]}" <<'PYTHON'
import json
import os
from pathlib import Path
import re
import stat
import subprocess
import sys

rules = [
    (('agent', 'client'), True, r'github\.com/[^"]*/(mass|mass-go)(/|")',
     'SDK production code must not import MASS'),
    (('agent', 'client'), True, r'MASS_[A-Z0-9_]+',
     'SDK production code must not depend on MASS environment conventions'),
    (('internal', 'tests/simulation', 'client', 'agent'), False,
     r'protocol mock|"protocol"\s*,\s*"mock"|--scenario|--sdk-test-handshakes',
     'legacy mock CLI dependency in SDK process adapter'),
]

def scan_error(error):
    raise error

for roots, production_only, pattern, description in rules:
    expression = re.compile(pattern)
    for root in roots:
        for directory, _, names in os.walk(root, onerror=scan_error):
            if production_only and {'tests', 'examples'}.intersection(Path(directory).parts):
                continue
            for name in sorted(names):
                path = Path(directory) / name
                if not name.endswith('.go') or path.is_symlink():
                    continue
                if not stat.S_ISREG(path.stat().st_mode):
                    continue
                if production_only and name.endswith('_test.go'):
                    continue
                for number, line in enumerate(path.read_text(encoding='utf-8').split('\n'), 1):
                    if expression.search(line):
                        print(f'{path}:{number}:{line}', file=sys.stderr)
                        sys.exit(description)

module = 'github.com/zoumo/agent-sdk-go/'
providers = set(sys.argv[1:])
adapter_paths = {f'agent/{provider}' for provider in providers}
acp_binding = 'github.com/ironpark/acp-go'
rows = subprocess.check_output(
    ['go', 'list', '-json', './agent/...', './client/...', './tests/simulation/...', './internal/testsupport/mocktest'],
    text=True,
)
decoder = json.JSONDecoder()
while rows.strip():
    item, end = decoder.raw_decode(rows.lstrip())
    rows = rows.lstrip()[end:]
    path = item['ImportPath']
    relative_path = path.removeprefix(module)
    parts = relative_path.split('/')
    provider = parts[1] if len(parts) > 1 and parts[1] in providers else None
    if module + 'agent/internal/interrupt' in item.get('Imports', []) and relative_path not in {'agent/codex', 'agent/claude', 'agent/opencode'}:
        sys.exit(f'{path} must not import agent/internal/interrupt')
    if module + 'agent/internal/modelcatalog' in item.get('Imports', []) and relative_path not in adapter_paths:
        sys.exit(f'{path} must not import agent/internal/modelcatalog')
    if module + 'agent/internal/discovery' in item.get('Imports', []) and relative_path not in adapter_paths:
        sys.exit(f'{path} must not import agent/internal/discovery')
    dependencies = item.get('Imports', []) + item.get('TestImports', []) + item.get('XTestImports', [])
    for dependency in dependencies:
        if dependency == acp_binding or dependency.startswith(acp_binding + '/'):
            if parts[:2] != ['client', 'antigravity']:
                sys.exit(f'{path} must use the native Antigravity client for ACP: {dependency}')
        assert not dependency.startswith(('github.com/zoumo/codex-sdk-go', 'github.com/zoumo/claude-agent-sdk-go')), (path, dependency)
        if provider:
            for other in providers - {provider}:
                for domain in ('agent', 'client'):
                    prefix = module + domain + '/' + other
                    assert dependency != prefix and not dependency.startswith(prefix + '/'), (path, dependency)
        if dependency.startswith((module + 'replay/', module + 'internal/replay/', 'github.com/zoumo/agent-sdk-testify')):
            sys.exit(f'{path} must use the public Replay entry point: {dependency}')
PYTHON
