#!/bin/sh
# Run go generate ./client/opencode/internal/wire from the module root.
# Set OPENCODE_OPENAPI to an absolute path to use a local copy.
set -eu
source_url=https://raw.githubusercontent.com/anomalyco/opencode/v2.6.4/packages/protocol/openapi.json
sha256=b5b8e91eabc016033fc3b0f2af0117a833e4a12fa344f66005b13ff60ca8f52b
tmp=$(mktemp -d ./generate.XXXXXXXX)
trap 'rm -rf "$tmp"' EXIT
if [ -n "${OPENCODE_OPENAPI:-}" ]; then
    cp "$OPENCODE_OPENAPI" "$tmp/openapi.json"
else
    curl -fsSL "$source_url" -o "$tmp/openapi.json"
fi
printf '%s  %s\n' "$sha256" "$tmp/openapi.json" | shasum -a 256 -c -
go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.9.0 \
    -config config.yaml -o "$tmp/client.gen.go" "$tmp/openapi.json"
mv "$tmp/client.gen.go" client.gen.go
