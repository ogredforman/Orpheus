# Release build: one stripped binary per platform into dist/, pure Go (SPEC §9 Portability, Build time).
$ErrorActionPreference = 'Stop'
$saved = @{ CGO_ENABLED = $env:CGO_ENABLED; GOOS = $env:GOOS; GOARCH = $env:GOARCH }
$timer = [Diagnostics.Stopwatch]::StartNew()
Push-Location (Join-Path $PSScriptRoot '..')
try {
    if (Test-Path dist) { Remove-Item -Recurse -Force dist }
    $env:CGO_ENABLED = '0'
    foreach ($target in 'windows/amd64', 'windows/arm64', 'linux/amd64', 'linux/arm64', 'darwin/amd64', 'darwin/arm64') {
        $os, $arch = $target -split '/'
        $ext = if ($os -eq 'windows') { '.exe' } else { '' }
        Write-Host "building $os/$arch"
        $env:GOOS = $os
        $env:GOARCH = $arch
        go build -trimpath -ldflags '-s -w' -o "dist/orpheus-$os-$arch$ext" ./cmd/orpheus
        if ($LASTEXITCODE -ne 0) { throw "go build failed for $target" }
    }
    Write-Host ("done in {0:N0}s" -f $timer.Elapsed.TotalSeconds)
} finally {
    # PowerShell scripts share the caller's environment; don't leave GOOS etc. set.
    foreach ($k in $saved.Keys) { if ($null -eq $saved[$k]) { Remove-Item "env:$k" -ErrorAction SilentlyContinue } else { Set-Item "env:$k" $saved[$k] } }
    Pop-Location
}
