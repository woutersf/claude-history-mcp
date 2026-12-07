#!/bin/sh
# Installs the claude-history binary to ~/.local/bin from the latest GitHub release.
set -eu
REPO=woutersf/claude-history-mcp
os=$(uname -s | tr A-Z a-z)
case "$(uname -m)" in x86_64|amd64) arch=amd64;; arm64|aarch64) arch=arm64;; *) echo "unsupported arch"; exit 1;; esac
dest="${CLAUDE_HISTORY_BIN_DIR:-$HOME/.local/bin}"
mkdir -p "$dest"
url="https://github.com/$REPO/releases/latest/download/claude-history_${os}_${arch}.tar.gz"
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
curl -fsSL "$url" | tar -xz -C "$tmp"
install -m 755 "$tmp/claude-history" "$dest/claude-history"
echo "installed $dest/claude-history"
case ":$PATH:" in *":$dest:"*) ;; *) echo "add $dest to your PATH";; esac
echo "next: claude-history sync   (first index of your history)"
