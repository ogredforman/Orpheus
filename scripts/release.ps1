# Local release (SPEC §9 Portability: CI is never required): build all targets, archive each with
# README and LICENSE, write SHA256SUMS, and publish a GitHub release. Usage: scripts/release.ps1 v1.0.0
param([Parameter(Mandatory)][string]$Tag)
$ErrorActionPreference = 'Stop'
Push-Location (Join-Path $PSScriptRoot '..')
$savedVersion = $env:VERSION
try {
    if (-not (Get-Command gh -ErrorAction SilentlyContinue)) { throw 'gh (GitHub CLI) is not installed: https://cli.github.com' }
    if (git status --porcelain) { throw 'the working tree has uncommitted changes' }
    # gh tags the remote, so the built commit must already be there, and a reused tag would fail only after the build.
    $head = git rev-parse HEAD
    try { $upstream = git rev-parse -q '@{u}' 2>$null } catch { $upstream = $null } # no upstream: git's stderr throws under Stop
    if ($upstream -ne $head) { throw 'HEAD is not pushed to its upstream branch: push it first' }
    git rev-parse -q --verify "refs/tags/$Tag" | Out-Null
    if ($LASTEXITCODE -eq 0) { throw "tag $Tag already exists" }
    $remote = git for-each-ref --format='%(upstream:remotename)' (git symbolic-ref -q HEAD)
    # ls-remote --exit-code: 0 found, 2 not found, anything else (network, auth) is not an answer.
    git ls-remote --exit-code --tags $remote "refs/tags/$Tag" | Out-Null
    if ($LASTEXITCODE -eq 0) { throw "tag $Tag already exists on $remote" }
    if ($LASTEXITCODE -ne 2) { throw "could not check tags on $remote (git ls-remote exited $LASTEXITCODE)" }

    $env:VERSION = $Tag
    & (Join-Path $PSScriptRoot 'build.ps1')
    Push-Location dist
    try {
        foreach ($bin in Get-ChildItem orpheus-*) {
            $name = $bin.BaseName
            $dir = "$name.tmp"
            New-Item -ItemType Directory $dir | Out-Null
            Move-Item $bin.Name (Join-Path $dir ('orpheus' + $bin.Extension))
            Copy-Item ../README.md, ../LICENSE $dir
            if ($bin.Extension -eq '.exe') {
                Compress-Archive -Path "$dir/*" -DestinationPath "$name.zip"
            } else {
                tar -czf "$name.tar.gz" -C $dir orpheus README.md LICENSE
                if ($LASTEXITCODE -ne 0) { throw "tar failed for $name" }
            }
            Remove-Item -Recurse $dir
        }
        $sums = Get-ChildItem *.zip, *.tar.gz | ForEach-Object { '{0}  {1}' -f (Get-FileHash $_.Name -Algorithm SHA256).Hash.ToLower(), $_.Name }
        [IO.File]::WriteAllText((Join-Path (Get-Location) 'SHA256SUMS'), ($sums -join "`n") + "`n")
    } finally { Pop-Location }

    gh release create $Tag (Get-ChildItem dist/*.zip, dist/*.tar.gz).FullName dist/SHA256SUMS --target $head --title "Orpheus $Tag" --generate-notes
    if ($LASTEXITCODE -ne 0) { throw 'gh release create failed' }
} finally {
    if ($null -eq $savedVersion) { Remove-Item env:VERSION -ErrorAction SilentlyContinue } else { $env:VERSION = $savedVersion }
    Pop-Location
}
