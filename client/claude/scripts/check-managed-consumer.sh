#!/usr/bin/env bash
# Fetch the published module into an independent consumer; no replace/go.work.
# Run after pushing the requested commit; dependency downloads require network access.
set -euo pipefail
version=${1:?usage: check-managed-consumer.sh COMMIT_OR_VERSION}
module=github.com/zoumo/agent-sdk-go
consumer_dir=$(mktemp -d /tmp/claude-sdk-consumer.XXXXXXXX)
cleanup() {
  chmod -R u+w "$consumer_dir"
  rm -rf "$consumer_dir"
}
trap cleanup EXIT
export GOWORK=off GOENV=off GOTOOLCHAIN=local GOFLAGS=
export GOPATH="$consumer_dir/go" GOMODCACHE="$consumer_dir/module-cache"
export GOPROXY="${SDK_CONSUMER_GOPROXY:-${GOPROXY:-https://proxy.golang.org,direct}}"
export GOSUMDB="${SDK_CONSUMER_GOSUMDB:-${GOSUMDB:-sum.golang.org}}"
cd "$consumer_dir"
cat > "$consumer_dir/go.mod" <<MOD
module managed-consumer

go 1.27.0

MOD
cat > "$consumer_dir/consumer_test.go" <<'GO'
package consumer

import (
    "context"
    claude "github.com/zoumo/agent-sdk-go/client/claude"
    "github.com/zoumo/agent-sdk-go/client/claude/types"
)

var _ func(context.Context) (claude.Received, error) = (*claude.Session)(nil).Receive

// Compile-only: go test runs no CLI or model calls.
func consumeConfig(ctx context.Context, config types.Options) error {
    opts := claude.OptionsFromTypes(config)
    opts.Subagents = claude.SubagentOptions{MaxNodes: 8}
    c, err := claude.Open(ctx, claude.SessionOptions(opts))
    if err != nil { return err }
    defer c.Close()
    r, err := c.Receive(ctx)
    if err != nil { return err }
    if native := r.Event; native != nil {
        var official *types.MessageOrigin = native.Origin
        var message *types.Message = native.Assistant
        _ = official
        _ = message
        _ = native.Raw
    }
    return nil
}
GO
go mod download -json "$module@$version" > "$consumer_dir/module.json"
python3 - "$consumer_dir/module.json" "$module" "$version" "$GOMODCACHE" <<'PYDOC'
import json, pathlib, re, sys
metadata, module, version, cache = sys.argv[1:]
download = json.loads(pathlib.Path(metadata).read_text())
assert download["Path"] == module, download
if re.fullmatch("[0-9a-f]{40}", version):
    assert download.get("Origin", {}).get("Hash") == version, download
directory = pathlib.Path(download["Dir"]).resolve()
assert directory.is_relative_to(pathlib.Path(cache).resolve()), directory
text = (directory / "client/claude/README.md").read_text()
code = text.split("```go\n", 1)[1].split("```", 1)[0]
target = pathlib.Path("docs/claude")
target.mkdir(parents=True)
(target / "main.go").write_text(code)
checked = code
if "## Go: configuration," in text:
    section = text.split("## Go: configuration,", 1)[1]
    comparison_code = section.split("```go\n", 1)[1].split("```", 1)[0]
    pathlib.Path("comparison.go").write_text(
        'package consumer\nimport ("context"; "fmt"; "encoding/json"; claude "github.com/zoumo/agent-sdk-go/client/claude")\n'
        + comparison_code
    )
    checked = code + "\n" + comparison_code
for symbol in (
    "Handle().Answer",
    "Handle().Input()",
    "AskUserQuestionInput",
    "QuestionAnswers",
    "Observation.Reason",
    "Stream.Delta",
):
    assert symbol in checked, f"Claude README snippet missing {symbol}"
PYDOC
go get "$module@$version"
go mod tidy
go mod verify
GOPROXY=off GOSUMDB=off go test ./...
printf 'External Claude consumer verified %s\n' "$version"
