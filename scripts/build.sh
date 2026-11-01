#!/usr/bin/env sh
# Release build: one binary per platform into dist/, pure Go.
# shortcut: plain cross-compile only (no version stamping, checksums, or archives), complete in PLAN 2.20.
set -eu
cd "$(dirname "$0")/.."
for target in windows/amd64 windows/arm64 linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do
	os=${target%/*}
	arch=${target#*/}
	ext=""
	[ "$os" = windows ] && ext=".exe"
	echo "building $os/$arch"
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -o "dist/orpheus-$os-$arch$ext" ./cmd/orpheus
done
