#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")"
lean="${LEAN_SYSROOT:+$LEAN_SYSROOT/bin/}lean"
pin=$(<lean-toolchain)
version=$("$lean" --version)
echo "$version"
if [[ "$pin" != leanprover/lean4:v4.34.1 || "$version" != "Lean (version ${pin##*:v},"* ]]; then
    echo "CoreLease requires leanprover/lean4:v4.34.1" >&2
    exit 1
fi

build=$(mktemp -d)
trap 'rm -rf "$build"' EXIT
export LEAN_PATH="$build"
"$lean" -DwarningAsError=true -o "$build/CoreLease.olean" CoreLease.lean
"$lean" -DwarningAsError=true Audit.lean
