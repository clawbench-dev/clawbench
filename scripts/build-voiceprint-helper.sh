#!/usr/bin/env bash
# Build the voiceprint helper and pack the release asset the server downloads.
#
# The server installs the helper from a GitHub release asset named
#   voiceprint-helper-<os>-<arch>-<tag>.tar.gz
# and unpacks it into <data-dir>/models/voiceprint/. This script produces that
# archive; the release workflow uploads it for every server build.
#
# The main server is CGO_ENABLED=0; this helper is the one native piece and is
# built separately. Output layout matches what the server looks for:
#
#   dist/voiceprint/voiceprint-helper
#   dist/voiceprint/lib/libonnxruntime.so
#   dist/voiceprint/lib/libsherpa-onnx-c-api.so
#
# Install by copying dist/voiceprint to <data-dir>/models/voiceprint/ (or put
# the helper next to the server binary and point CLAWBENCH_VOICEPRINT_HELPER at
# it). The server sets LD_LIBRARY_PATH to that lib/ directory.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
out="${1:-$root/dist/voiceprint}"
# A relative path is resolved against the repo root, not helper/ (the script
# cd's there before building).
mkdir -p "$out"
out="$(cd "$out" && pwd)"
# "dev" is a real label, not "no label": the server accepts a locally built
# archive only when it can name it, and the same name is what makes the install
# button work on a build that was never published.
tag="${2:-dev}"

case "$(uname -m)" in
  x86_64|amd64) triple="x86_64-unknown-linux-gnu" ;;
  aarch64|arm64) triple="aarch64-unknown-linux-gnu" ;;
  *) echo "unsupported arch: $(uname -m)" >&2; exit 1 ;;
esac

cd "$root/helper"
version_ldflags=""
if [[ -n "$tag" ]]; then
  version_ldflags="-X main.buildVersion=${tag#v}"
fi
GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" go build -trimpath \
  -ldflags "$version_ldflags" -o "$out/voiceprint-helper" .

moddir="$(go list -m -f '{{.Dir}}' github.com/k2-fsa/sherpa-onnx-go-linux/v2)"
mkdir -p "$out/lib"
cp "$moddir/lib/$triple/libsherpa-onnx-c-api.so" "$out/lib/"
cp "$moddir/lib/$triple/libonnxruntime.so" "$out/lib/"

echo "built:"
ls -lh "$out/voiceprint-helper" "$out/lib"

if [[ -n "$tag" ]]; then
  case "$(uname -m)" in
    x86_64|amd64) arch="amd64" ;;
    aarch64|arm64) arch="arm64" ;;
  esac
  asset="voiceprint-helper-linux-$arch-$tag.tar.gz"
  (cd "$out" && tar czf "$asset" voiceprint-helper lib)
  echo "asset: $out/$asset"
fi
