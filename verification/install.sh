#!/usr/bin/env bash
set -euo pipefail

destination=${1:?Choose a new directory outside the checkout}
tlc_checksum=$(<"$(dirname "$0")/tla2tools.sha256")
pin=$(<"$(dirname "$0")/lean-toolchain")
version=${pin##*:v}
mkdir "$destination"
cd "$destination"
case "$(uname -sm)" in
  "Linux x86_64")
    platform=linux
    checksum=3013aba02bb8bf31b1cf8c9d956d60fb95bb1c10920dfe91abcaa59cb461ddac ;;
  "Linux aarch64")
    platform=linux_aarch64
    checksum=b4bcf1d79f1b5859c04625058d3707701d87a65815f7f0686a1f14df821954c5 ;;
  "Darwin arm64")
    platform=darwin_aarch64
    checksum=9019fcd34e93fddf0ecf9d40d28f05a86ba563ac3b701a9c5116ce1c96379360 ;;
  "Darwin x86_64")
    platform=darwin
    checksum=60b45c76003a4561fb66d7ec2003569006d255d2860179445e56d3e2a029090e ;;
  *) echo "Unsupported Lean platform" >&2; exit 1 ;;
esac
archive="lean-$version-$platform"
curl -fsSL --retry 3 -o tla2tools.jar https://github.com/tlaplus/tlaplus/releases/download/v1.7.4/tla2tools.jar
curl -fsSL --retry 3 -o lean.zip "https://github.com/leanprover/lean4/releases/download/v$version/$archive.zip"
shasum -a 256 -c <<EOF
$tlc_checksum  tla2tools.jar
$checksum  lean.zip
EOF
unzip -q lean.zip
mv "$archive" lean
rm lean.zip
