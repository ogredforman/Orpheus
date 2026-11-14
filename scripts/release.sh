#!/usr/bin/env sh
# Local release (SPEC §9 Portability: CI is never required): build all targets, archive each with
# README and LICENSE, write SHA256SUMS, and publish a GitHub release. Usage: scripts/release.sh v1.0.0
set -eu
cd "$(dirname "$0")/.."
tag=${1:?usage: scripts/release.sh <tag, e.g. v1.0.0>}
command -v gh >/dev/null || { echo "gh (GitHub CLI) is not installed: https://cli.github.com" >&2; exit 1; }
command -v zip >/dev/null || { echo "zip is not installed (on Windows use scripts/release.ps1)" >&2; exit 1; }
[ -z "$(git status --porcelain)" ] || { echo "the working tree has uncommitted changes" >&2; exit 1; }
# gh tags the remote, so the built commit must already be there, and a reused tag would fail only after the build.
head=$(git rev-parse HEAD)
[ "$(git rev-parse -q '@{u}' 2>/dev/null)" = "$head" ] || { echo "HEAD is not pushed to its upstream branch: push it first" >&2; exit 1; }
git rev-parse -q --verify "refs/tags/$tag" >/dev/null && { echo "tag $tag already exists" >&2; exit 1; }
remote=$(git for-each-ref --format='%(upstream:remotename)' "$(git symbolic-ref -q HEAD)")
# ls-remote --exit-code: 0 found, 2 not found, anything else (network, auth) is not an answer.
rc=0
git ls-remote --exit-code --tags "$remote" "refs/tags/$tag" >/dev/null || rc=$?
case $rc in
0) echo "tag $tag already exists on $remote" >&2; exit 1 ;;
2) ;;
*) echo "could not check tags on $remote (git ls-remote exited $rc)" >&2; exit 1 ;;
esac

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
gh release create "$tag" dist/*.zip dist/*.tar.gz dist/SHA256SUMS --target "$head" --title "Orpheus $tag" --generate-notes
