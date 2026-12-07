#!/bin/sh
# Usage: scripts/release.sh v0.1.0   (needs gh, go)
set -eu
v=$1; out=dist; rm -rf $out; mkdir -p $out
for t in darwin/amd64 darwin/arm64 linux/amd64 linux/arm64; do
  os=${t%/*}; arch=${t#*/}; d=$(mktemp -d)
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=${v#v}" -o "$d/claude-history" ./cmd/claude-history
  tar -czf "$out/claude-history_${os}_${arch}.tar.gz" -C "$d" claude-history
done
gh release create "$v" $out/*.tar.gz --title "$v" --generate-notes
