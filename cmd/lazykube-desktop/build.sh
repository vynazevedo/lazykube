#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
OUT="${1:-lazykube-desktop}"
VERSION="${VERSION:-dev}"
if ! [[ "$VERSION" =~ ^[0-9A-Za-z][0-9A-Za-z.+-]{0,63}$ ]]; then
  echo "VERSION invalida: $VERSION" >&2
  exit 2
fi
CGO_ENABLED=1 exec go build -tags production,gtk3 -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o "$OUT" .
