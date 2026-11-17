#!/usr/bin/env sh
# Build the multi-arch Docker image locally and push it to GHCR (SPEC §9 Portability: CI is never required).
# Needs `docker login ghcr.io` first. Usage: scripts/docker-push.sh v1.0.0
set -eu
cd "$(dirname "$0")/.."
tag=${1:?usage: scripts/docker-push.sh <tag, e.g. v1.0.0>}
image=ghcr.io/ogredforman/orpheus
docker buildx version >/dev/null || { echo "docker buildx is not available: install Docker Desktop or the buildx plugin" >&2; exit 1; }
[ -z "$(git status --porcelain)" ] || { echo "the working tree has uncommitted changes" >&2; exit 1; }
# The default docker driver can't build for two platforms on every engine; a docker-container builder can.
docker buildx inspect orpheus >/dev/null 2>&1 || docker buildx create --name orpheus --driver docker-container >/dev/null
docker buildx build --builder orpheus --platform linux/amd64,linux/arm64 --build-arg "VERSION=$tag" \
	-t "$image:$tag" -t "$image:latest" --push .
