# Builds standalone LawBridge binaries into dist/.
#
# Every binary is a single static executable (CGO disabled): copy it to any
# machine of that OS/arch and run it; nothing else needs installing.
#
#   LawBridge-windows-<arch>.exe     desktop app, Windows targets only (it
#                                    uses the WebView2 runtime that ships
#                                    with Windows 10/11)
#   lawbridge-cli-<os>-<arch>[.exe]  command-line tool
#
# The names differ by more than case: Windows file names are not
# case-sensitive.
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
    $setVersion = "-X github.com/lawless0910/LawBridge/internal/buildinfo.Version=$Version"
    $built = @()
    try {
        foreach ($t in $Targets) {
            $os, $arch = $t.Split('/')
            $env:GOOS = $os
            $env:GOARCH = $arch
            $ext = ''
            if ($os -eq 'windows') { $ext = '.exe' }

            $out = Join-Path $dist "lawbridge-cli-$os-$arch$ext"
            & go build -trimpath -ldflags "-s -w $setVersion" -o $out ./cmd/lawbridge
            if ($LASTEXITCODE -ne 0) { throw "CLI build failed for $t" }
            $built += $out
            Write-Host "built $out"

            # Wails needs cgo on every OS except Windows.
            if ($os -eq 'windows') {
                $out = Join-Path $dist "LawBridge-$os-$arch.exe"
                & go build -tags desktop,production -trimpath -ldflags "-s -w -H windowsgui $setVersion" -o $out ./cmd/lawbridge-gui
                if ($LASTEXITCODE -ne 0) { throw "desktop app build failed for $t" }
                $built += $out
                Write-Host "built $out"
            }
        }
    }
    finally {
        foreach ($k in $saved.Keys) { Set-Item "env:$k" -Value $saved[$k] -ErrorAction SilentlyContinue }
        if (-not $saved.GOOS) { Remove-Item env:GOOS -ErrorAction SilentlyContinue }
        if (-not $saved.GOARCH) { Remove-Item env:GOARCH -ErrorAction SilentlyContinue }
        if (-not $saved.CGO_ENABLED) { Remove-Item env:CGO_ENABLED -ErrorAction SilentlyContinue }
    }

    # Checksums so a copied binary can be verified on the target machine:
    #   Get-FileHash LawBridge-windows-amd64.exe -Algorithm SHA256
    $sums = foreach ($f in $built) {
        '{0}  {1}' -f (Get-FileHash $f -Algorithm SHA256).Hash.ToLower(), (Split-Path -Leaf $f)
    }
    $sums | Set-Content -Encoding ascii (Join-Path $dist 'SHA256SUMS')
    Write-Host "version $Version; checksums in dist\SHA256SUMS"
}
finally {
    Pop-Location
}
