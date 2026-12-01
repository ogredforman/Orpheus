#!/usr/bin/env sh
# Publish the GitHub release, then the Docker image, for one tag. Usage: scripts/release-both.sh v1.0.0
set -eu
cd "$(dirname "$0")/.."
tag=${1:?usage: scripts/release-both.sh <tag, e.g. v1.0.0>}
scripts/release.sh "$tag"
scripts/docker-push.sh "$tag"
