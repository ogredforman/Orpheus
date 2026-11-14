# Local release (SPEC §9 Portability: CI is never required): build all targets, archive each with
# README and LICENSE, write SHA256SUMS, and publish a GitHub release. Usage: scripts/release.ps1 v1.0.0
param([Parameter(Mandatory)][string]$Tag)
$ErrorActionPreference = 'Stop'
Push-Location (Join-Path $PSScriptRoot '..')
$savedVersion = $env:VERSION
try {
    if (-not (Get-Command gh -ErrorAction SilentlyContinue)) { throw 'gh (GitHub CLI) is not installed: https://cli.github.com' }
    if (git status --porcelain) { throw 'the working tree has uncommitted changes' }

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

    gh release create $Tag (Get-ChildItem dist/*.zip, dist/*.tar.gz).FullName dist/SHA256SUMS --title "Orpheus $Tag" --generate-notes
    if ($LASTEXITCODE -ne 0) { throw 'gh release create failed' }
} finally {
    if ($null -eq $savedVersion) { Remove-Item env:VERSION -ErrorAction SilentlyContinue } else { $env:VERSION = $savedVersion }
    Pop-Location
}
