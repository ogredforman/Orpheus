# Publish the GitHub release, then the Docker image, for one tag. Usage: scripts/release-both.ps1 v1.0.0
param([Parameter(Mandatory)][string]$Tag)
$ErrorActionPreference = 'Stop'
& (Join-Path $PSScriptRoot 'release.ps1') $Tag
& (Join-Path $PSScriptRoot 'docker-push.ps1') $Tag
