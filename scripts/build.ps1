# Builds standalone lawbridge binaries into dist/.
#
# The output is a single static executable per target (CGO disabled): copy it
# to any machine of that OS/arch and run it; nothing else needs installing.
#
# Usage:
#   powershell -ExecutionPolicy Bypass -File scripts\build.ps1
#   powershell -ExecutionPolicy Bypass -File scripts\build.ps1 -Targets windows/amd64,linux/amd64 -Version v0.1.0
param(
    [string[]]$Targets = @('windows/amd64', 'windows/arm64'),
    [string]$Version
)

$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
try {
    if (-not $Version) {
        # Computed before ErrorActionPreference=Stop: in Windows PowerShell 5.1
        # any stderr from a native command would otherwise abort the script.
        $Version = & git describe --tags --always --dirty 2>$null
        if (-not $Version) { $Version = 'dev' }
    }
    $ErrorActionPreference = 'Stop'

    $dist = Join-Path $root 'dist'
    New-Item -ItemType Directory -Force $dist | Out-Null

    $saved = @{ GOOS = $env:GOOS; GOARCH = $env:GOARCH; CGO_ENABLED = $env:CGO_ENABLED }
    $env:CGO_ENABLED = '0'
    $ldflags = "-s -w -X github.com/lawless0910/LawBridge/internal/buildinfo.Version=$Version"
    $built = @()
    try {
        foreach ($t in $Targets) {
            $os, $arch = $t.Split('/')
            $ext = ''
            if ($os -eq 'windows') { $ext = '.exe' }
            $out = Join-Path $dist "lawbridge-$os-$arch$ext"
            $env:GOOS = $os
            $env:GOARCH = $arch
            & go build -trimpath -ldflags $ldflags -o $out ./cmd/lawbridge
            if ($LASTEXITCODE -ne 0) { throw "build failed for $t" }
            $built += $out
            Write-Host "built $out"
        }
    }
    finally {
        foreach ($k in $saved.Keys) { Set-Item "env:$k" -Value $saved[$k] -ErrorAction SilentlyContinue }
        if (-not $saved.GOOS) { Remove-Item env:GOOS -ErrorAction SilentlyContinue }
        if (-not $saved.GOARCH) { Remove-Item env:GOARCH -ErrorAction SilentlyContinue }
        if (-not $saved.CGO_ENABLED) { Remove-Item env:CGO_ENABLED -ErrorAction SilentlyContinue }
    }

    # Checksums so a copied binary can be verified on the target machine:
    #   Get-FileHash lawbridge-windows-amd64.exe -Algorithm SHA256
    $sums = foreach ($f in $built) {
        '{0}  {1}' -f (Get-FileHash $f -Algorithm SHA256).Hash.ToLower(), (Split-Path -Leaf $f)
    }
    $sums | Set-Content -Encoding ascii (Join-Path $dist 'SHA256SUMS')
    Write-Host "version $Version; checksums in dist\SHA256SUMS"
}
finally {
    Pop-Location
}
