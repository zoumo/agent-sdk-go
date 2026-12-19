#!/usr/bin/env bash
# Reject reintroduction of the retired external testify CLI workflow.
set -euo pipefail

root=${1:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)}
cd "$root"
go_binary=${GO:-go}

python3 - <<'PY'
import os
from pathlib import Path
import re
import stat
import sys

excluded_directories = {'.artifacts', '.git', '.scratch', 'replay'}
excluded_files = {
    'scripts/check-removed-cli-surfaces.sh',
    'tests/gates/contraction_test.go',
    'go.mod',
    'go.sum',
}
documentation = {
    'docs/architecture.md', 'docs/testing-standards.md', 'docs/testing.md',
    'tests/simulation/README.md', 'README.md',
}
rules = [
    ('all', r'AGENT_SDK_TESTIFY_BIN|CLAUDE_GO_REPLAY_COMPLETE',
     'external testify executable environment and completion file must remain removed'),
    ('all', r'with-agent-sdk-testify|scripts/agent-sdk-testify-version\.json',
     'external testify wrapper and version manifest must remain removed'),
    ('documentation',
     r'(?i)launcher|wrapper|result\s+(descriptor|notice)|progress\s+descriptor|process\s+receipt|receipt\.json|executions/index\.json|schema-[34]|schemaVersion\s+[34]',
     'retired testify process workflow terms must remain absent from required documentation'),
    ('all',
     r"""(^\s*|[;&|()]\s*|(exec|command|env|nohup|sudo)\s+)([.]?/)?([\w.-]+/)*agent-sdk-testify([\s;&|)]|$)|["']agent-sdk-testify["']""",
     'external testify executable must not be launched'),
    ('go',
     r'func \([\w]+ \*?Session\) (Run|Command|Launcher)\(|Options\.Complete|\.options\.Complete|options\.Complete|\bComplete\s+func',
     'bridge byte-copy, completion, command, and launcher entry points must remain removed'),
    ('legacy-disconnect', r'\bErrDisconnected\b',
     'the retired bridge disconnect error must remain removed'),
    ('connection', r'json:"(command|launcher|pid|resultDescriptor|progressDescriptor)"',
     'process-oriented simulation connection contract must remain removed'),
    ('production', r'resultDescriptor|progressDescriptor|executions/index\.json|receipt\.json|receipts/',
     'result notice, progress descriptor, and process receipt parsing must remain removed'),
    ('production',
     r'(schemaVersion|SchemaVersion)[^\x00-\x1f\x7f]*(==|!=|<|>|\brange\b)[^\x00-\x1f\x7f]*(^|[^0-9])[34]([^0-9]|$)',
     'schema-3 and schema-4 comparison readers must remain removed'),
    ('production', r'(?is)(schemaVersion|SchemaVersion)[\s\S]{0,300}?case\s+[^:]*\b[34]\b',
     'schema-3 and schema-4 switch readers must remain removed'),
]
rules = [(scope, re.compile(pattern), description) for scope, pattern, description in rules]
native_acp_import = re.compile(
    r'(?m)^[ \t]*(?:import[ \t]+)?native[ \t]+"github\.com/zoumo/agent-sdk-go/client/antigravity"[ \t]*$'
)
non_native_disconnect = re.compile(r'(?<!\bnative\.)\bErrDisconnected\b')
# OpenCode's generated MCP and shell models carry command, and its server info carries pid.
opencode_connection = re.compile(r'json:"(launcher|resultDescriptor|progressDescriptor)"')
failed = False

def scan_error(error):
    raise error

try:
    for directory, directories, names in os.walk('.', onerror=scan_error):
        if directory == '.':
            directories[:] = sorted(set(directories) - excluded_directories)
        if directory in ('./tests', './internal', './scripts'):
            directories[:] = [name for name in directories if name != 'replay']
        if directory == './internal/testsupport':
            directories[:] = [name for name in directories if name != 'replaytest']
        for name in sorted(names):
            path = Path(directory) / name
            relative = path.as_posix()
            if relative in excluded_files or path.is_symlink():
                continue
            if not stat.S_ISREG(path.stat().st_mode):
                continue
            content = path.read_bytes()
            if b'\0' in content:
                continue
            text = content.decode('utf-8', errors='replace')
            scopes = {'all'}
            if relative in documentation or relative.startswith('tests/simulation/docs/'):
                scopes.add('documentation')
            if name.endswith('.go'):
                scopes.add('go')
                # The native ACP client defines its own transport disconnect error.
                if not relative.startswith('client/antigravity/'):
                    scopes.add('legacy-disconnect')
                if not name.endswith('_test.go'):
                    scopes.add('production')
                    # The Pi response and ACP MCP server use native "command" tags.
                    if (relative not in {'client/pi/session.go', 'client/antigravity/operations.go'}
                            and not relative.startswith(('client/codex/types/', 'client/claude/types/', 'agent/'))):
                        scopes.add('connection')
            for scope, pattern, description in rules:
                if scope not in scopes:
                    continue
                expression = pattern
                if scope == 'connection' and relative == 'client/opencode/internal/wire/client.gen.go':
                    expression = opencode_connection
                if (scope == 'legacy-disconnect' and relative.startswith('agent/antigravity/')
                        and native_acp_import.search(text)):
                    expression = non_native_disconnect
                matches = []
                if expression.flags & re.DOTALL:
                    match = expression.search(text)
                    if match:
                        number = text.count('\n', 0, match.start()) + 1
                        matches.append((number, text.split('\n')[number - 1]))
                else:
                    matches = [(number, line) for number, line in enumerate(text.split('\n'), 1)
                               if expression.search(line)]
                if matches:
                    for number, line in matches:
                        print(f'{relative}:{number}:{line}', file=sys.stderr)
                    print(description, file=sys.stderr)
                    failed = True
except OSError as error:
    print(f'surface scan failed: {error}', file=sys.stderr)
    failed = True

for name in ('scripts/with-agent-sdk-testify.sh', 'scripts/agent-sdk-testify-version.json'):
    path = Path(name)
    if path.exists() or path.is_symlink():
        print(f'removed testify wrapper path must remain absent: {name}', file=sys.stderr)
        failed = True

sys.exit(1 if failed else 0)
PY

if ! bridge_imports=$("$go_binary" list -f '{{range .Imports}}{{println .}}{{end}}' ./internal/testsupport/mocktest); then
  echo "unable to inspect internal/testsupport/mocktest imports" >&2
  exit 1
elif printf '%s\n' "$bridge_imports" | grep -qx 'os/exec'; then
  echo "the in-process bridge must not launch an executable" >&2
  exit 1
fi

printf 'removed testify CLI surfaces are absent\n'
