#!/usr/bin/env sh
# Build the multi-arch Docker image locally and push it to GHCR (SPEC §9 Portability: CI is never required).
# Needs `docker login ghcr.io` first. Usage: scripts/docker-push.sh v1.0.0
set -eu
cd "$(dirname "$0")/.."
tag=${1:?usage: scripts/docker-push.sh <tag, e.g. v1.0.0>}
image=ghcr.io/ogredforman/orpheus
docker buildx version >/dev/null || { echo "docker buildx is not available: install Docker Desktop or the buildx plugin" >&2; exit 1; }
[ -z "$(git status --porcelain)" ] || { echo "the working tree has uncommitted changes" >&2; exit 1; }
# Only push a published release: the tag must be on the remote (scripts/release.sh creates it) and on HEAD.
case $tag in v*) ;; *) echo "tag must start with v, e.g. v1.0.0" >&2; exit 1 ;; esac
# A checked-out tag detaches HEAD, so there is no branch upstream: use origin then.
branch=$(git symbolic-ref -q HEAD || true)
remote=origin
[ -z "$branch" ] || remote=$(git for-each-ref --format='%(upstream:remotename)' "$branch")
[ -n "$remote" ] || { echo "the current branch has no upstream remote" >&2; exit 1; }
git fetch -q "$remote" "refs/tags/$tag:refs/tags/$tag" || { echo "tag $tag is not on $remote: run scripts/release.sh $tag first" >&2; exit 1; }
[ "$(git rev-parse "$tag^{commit}")" = "$(git rev-parse HEAD)" ] || { echo "tag $tag is not on HEAD: check out $tag first" >&2; exit 1; }
docker info >/dev/null 2>&1 || { echo "Docker isn't running: start Docker and try again" >&2; exit 1; }
# The default docker driver can't build for two platforms on every engine; a docker-container builder can.
docker buildx inspect orpheus >/dev/null 2>&1 || docker buildx create --name orpheus --driver docker-container >/dev/null
docker buildx build --builder orpheus --platform linux/amd64,linux/arm64 --build-arg "VERSION=$tag" \
	-t "$image:$tag" -t "$image:latest" --push .
