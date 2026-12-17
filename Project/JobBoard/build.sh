#!/usr/bin/env bash
set -euo pipefail

module_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "$module_dir/../.." && pwd)"
cd "$module_dir"

goos="${GOOS:-$(go env GOOS)}"
goarch="${GOARCH:-$(go env GOARCH)}"
version="${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}"
commit="$(git rev-parse HEAD 2>/dev/null || echo unknown)"
date="$(git log -1 --format=%cI 2>/dev/null || echo unknown)"

exe=""
if [ "$goos" = "windows" ]; then exe=".exe"; fi
out="$repo_root/Build/JobBoard/${goos}_${goarch}/jobboard$exe"

CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" go build -trimpath \
  -ldflags "-s -w -X main.version=$version -X main.commit=$commit -X main.date=$date" \
  -o "$out" ./cmd/jobboard

echo "$out"
