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
    # The default docker driver can't build for two platforms on every engine; a docker-container builder can.
    try { docker buildx inspect orpheus 2>$null | Out-Null } catch {} # missing builder: stderr throws under Stop
    if ($LASTEXITCODE -ne 0) {
        docker buildx create --name orpheus --driver docker-container | Out-Null
        if ($LASTEXITCODE -ne 0) { throw 'could not create the buildx builder' }
    }
    docker buildx build --builder orpheus --platform linux/amd64,linux/arm64 --build-arg "VERSION=$Tag" `
        -t "${image}:$Tag" -t "${image}:latest" --push .
    if ($LASTEXITCODE -ne 0) { throw "docker buildx build exited $LASTEXITCODE" }
}
finally { Pop-Location }
