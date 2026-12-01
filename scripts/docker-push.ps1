# Build the multi-arch Docker image locally and push it to GHCR (SPEC §9 Portability: CI is never required).
# Needs `docker login ghcr.io` first. Usage: scripts/docker-push.ps1 v1.0.0
param([Parameter(Mandatory)][string]$Tag)
$ErrorActionPreference = 'Stop'
$image = 'ghcr.io/ogredforman/orpheus'
Push-Location (Join-Path $PSScriptRoot '..')
try {
    if (-not (Get-Command docker -ErrorAction SilentlyContinue)) { throw 'docker is not installed: https://docs.docker.com/get-docker/' }
    docker buildx version | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'docker buildx is not available: install Docker Desktop or the buildx plugin' }
    if (git status --porcelain) { throw 'the working tree has uncommitted changes' }
    # Only push a published release: the tag must be on the remote (scripts/release.ps1 creates it) and on HEAD.
    if (-not $Tag.StartsWith('v')) { throw 'tag must start with v, e.g. v1.0.0' }
    # A checked-out tag detaches HEAD, so there is no branch upstream: use origin then.
    $branch = git symbolic-ref -q HEAD
    $remote = if ($branch) { git for-each-ref --format='%(upstream:remotename)' $branch } else { 'origin' }
    if (-not $remote) { throw 'the current branch has no upstream remote' }
    try { git fetch -q $remote "refs/tags/${Tag}:refs/tags/$Tag" 2>$null } catch {} # git's stderr throws under Stop
    if ($LASTEXITCODE -ne 0) { throw "tag $Tag is not on ${remote}: run scripts/release.ps1 $Tag first" }
    if ((git rev-parse "$Tag^{commit}") -ne (git rev-parse HEAD)) { throw "tag $Tag is not on HEAD: check out $Tag first" }
    try { docker info 2>$null | Out-Null } catch {}
    if ($LASTEXITCODE -ne 0) { throw "Docker isn't running: start Docker and try again" }
    # The default docker driver can't build for two platforms on every engine; a docker-container builder can.
    try { docker buildx inspect orpheus 2>$null | Out-Null } catch {} # missing builder (daemon checked above): stderr throws under Stop
    if ($LASTEXITCODE -ne 0) {
        docker buildx create --name orpheus --driver docker-container | Out-Null
        if ($LASTEXITCODE -ne 0) { throw 'could not create the buildx builder' }
    }
    docker buildx build --builder orpheus --platform linux/amd64,linux/arm64 --build-arg "VERSION=$Tag" `
        -t "${image}:$Tag" -t "${image}:latest" --push .
    if ($LASTEXITCODE -ne 0) { throw "docker buildx build exited $LASTEXITCODE" }
}
finally { Pop-Location }
