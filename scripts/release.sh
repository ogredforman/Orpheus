#!/usr/bin/env sh
# Local release (SPEC §9 Portability: CI is never required): build all targets, archive each with
# README and LICENSE, write SHA256SUMS, and publish a GitHub release. Usage: scripts/release.sh v1.0.0
set -eu
cd "$(dirname "$0")/.."
tag=${1:?usage: scripts/release.sh <tag, e.g. v1.0.0>}
command -v gh >/dev/null || { echo "gh (GitHub CLI) is not installed: https://cli.github.com" >&2; exit 1; }
command -v zip >/dev/null || { echo "zip is not installed (on Windows use scripts/release.ps1)" >&2; exit 1; }
[ -z "$(git status --porcelain)" ] || { echo "the working tree has uncommitted changes" >&2; exit 1; }

VERSION=$tag scripts/build.sh
cd dist
for bin in orpheus-*; do
	name=${bin%.exe}
	dir=$name.tmp
	mkdir "$dir"
	cp ../README.md ../LICENSE "$dir/"
	case $bin in
	*.exe) mv "$bin" "$dir/orpheus.exe" && (cd "$dir" && zip -q "../$name.zip" ./*) ;;
	*) mv "$bin" "$dir/orpheus" && tar -czf "$name.tar.gz" -C "$dir" orpheus README.md LICENSE ;;
	esac
	rm -r "$dir"
done
if command -v sha256sum >/dev/null; then sha256sum *.zip *.tar.gz; else shasum -a 256 *.zip *.tar.gz; fi >SHA256SUMS
cd ..
gh release create "$tag" dist/*.zip dist/*.tar.gz dist/SHA256SUMS --title "Orpheus $tag" --generate-notes
