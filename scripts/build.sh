#!/usr/bin/env sh
# Release build: one stripped binary per platform into dist/, pure Go (SPEC §9 Portability, Build time).
set -eu
cd "$(dirname "$0")/.."
start=$(date +%s)
rm -rf dist
for target in windows/amd64 windows/arm64 linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do
	os=${target%/*}
	arch=${target#*/}
	ext=""
	[ "$os" = windows ] && ext=".exe"
	echo "building $os/$arch"
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w" -o "dist/orpheus-$os-$arch$ext" ./cmd/orpheus
done
echo "done in $(($(date +%s) - start))s"
