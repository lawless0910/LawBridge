# Builds LawBridge into dist/, which holds build output only. Each run
# replaces what the previous one built:
#
#   dist\LawBridge\                      the desktop app as a portable folder:
#       LawBridge.exe                    Windows x64 (also runs on Windows 11
#                                        on Arm)
#       ARM64\LawBridge.exe              Windows on Arm
#       README.txt                       for end users (Vietnamese)
#       THIRD_PARTY_NOTICES.txt          licenses of the code compiled in
#   dist\LawBridge-Setup\                the folder to copy to other PCs:
#       LawBridge-Setup-<version>.exe    installer made from the portable
#                                        folder by installer\LawBridge.iss
#                                        (needs Inno Setup 6.6+; skipped with
#                                        a warning if ISCC.exe is not found)
#       HUONG-DAN-SU-DUNG.txt            how to install and use it
#                                        (Vietnamese)
#   dist\cli\lawbridge-cli-<os>-<arch>[.exe]   command-line tool
#   dist\SHA256SUMS
#
# The portable folder keeps its name, so a shortcut to
# dist\LawBridge\LawBridge.exe always starts the latest build. LawBridge may
# even be running from there during a build: it keeps running, and the next
# start runs the new build (see Clear-Dist).
#
# Every executable is static (CGO disabled). The desktop app needs only the
# WebView2 runtime that ships with Windows 10/11.
#
# Usage:
#   powershell -ExecutionPolicy Bypass -File scripts\build.ps1
#   powershell -ExecutionPolicy Bypass -File scripts\build.ps1 -Targets windows/amd64,linux/amd64 -Version v0.1.0
#   powershell -ExecutionPolicy Bypass -File scripts\build.ps1 -Iscc 'D:\Inno Setup 6\ISCC.exe'
param(
    [string[]]$Targets = @('windows/amd64', 'windows/arm64'),
    [string]$Version,
    [string]$Iscc
)

$root = Split-Path -Parent $PSScriptRoot

# Text for Windows users: UTF-8 with BOM and CRLF line ends, so that every
# Notepad version shows the Vietnamese text correctly.
function Write-WindowsText([string]$Path, [string]$Text) {
    $Text = ($Text -replace "`r`n", "`n") -replace "`n", "`r`n"
    [IO.File]::WriteAllText($Path, $Text, (New-Object System.Text.UTF8Encoding $true))
}

# Licenses of everything compiled into the desktop app: Go itself, the Go
# modules it imports and the vendored xterm.js. GOOS/GOARCH must be set to a
# Windows target, since imports differ between platforms.
function Get-Notices {
    $parts = New-Object System.Collections.Generic.List[string]
    $add = {
        param([string]$Title, [string[]]$Files)
        $body = ($Files | ForEach-Object { [IO.File]::ReadAllText($_).Trim() }) -join "`n`n"
        $parts.Add(('=' * 78) + "`n" + $Title + "`n" + ('=' * 78) + "`n`n" + $body)
    }
    & $add "Go $(& go env GOVERSION) (runtime and standard library)" @(Join-Path (& go env GOROOT) 'LICENSE')
    $mods = & go list -deps -tags desktop,production -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}|{{.Dir}}{{end}}{{end}}' ./cmd/lawbridge-gui
    if ($LASTEXITCODE -ne 0) { throw 'go list failed' }
    foreach ($m in $mods | Sort-Object -Unique) {
        $name, $dir = $m.Split('|')
        $files = @(Get-ChildItem -LiteralPath $dir -File | Where-Object Name -Match '^(LICEN[CS]E|COPYING|NOTICE)' | ForEach-Object FullName)
        if (-not $files) { throw "no license file for $name in $dir" }
        & $add $name $files
    }
    $vendor = Join-Path $root 'cmd\lawbridge-gui\frontend\vendor\xterm'
    $versions = @{}
    foreach ($line in Get-Content (Join-Path $vendor 'VERSIONS.txt')) {
        if ($line -match '^\s*(@xterm/\S+)\s+(\S+)') { $versions[$Matches[1]] = $Matches[2] }
    }
    foreach ($f in Get-ChildItem (Join-Path $vendor 'LICENSE-*.txt')) {
        $pkg = '@xterm/' + ($f.BaseName -replace '^LICENSE-', '')
        if (-not $versions[$pkg]) { throw "no version for $pkg in VERSIONS.txt" }
        & $add "$pkg $($versions[$pkg]) (npm)" @($f.FullName)
    }
    "LawBridge includes the following third-party software, under the licenses shown.`n`n" + ($parts -join "`n`n") + "`n"
}

# Deletes everything inside dist\ for a new build. Windows refuses to delete
# a running program's exe but lets it be renamed, so such an exe is set aside
# as a hidden "<name>.<random>.old" file in its folder; the program keeps
# running, and a later build deletes the file once the program has exited.
function Clear-Dist([string]$Dist) {
    if (-not (Test-Path -LiteralPath $Dist)) { return }
    # Deepest first, so that each folder is reached after its contents.
    $items = Get-ChildItem -LiteralPath $Dist -Recurse -Force | Sort-Object { $_.FullName.Length } -Descending
    foreach ($i in $items) {
        if ($i.PSIsContainer) {
            if (-not (Get-ChildItem -LiteralPath $i.FullName -Force)) { Remove-Item -LiteralPath $i.FullName -Force -ErrorAction Stop }
            continue
        }
        try {
            Remove-Item -LiteralPath $i.FullName -Force -ErrorAction Stop
        }
        catch {
            if ($i.Extension -eq '.old') {
                Write-Warning "$($i.FullName) is still in use; a later build will delete it"
            }
            elseif ($i.Extension -eq '.exe') {
                $aside = '{0}.{1}.old' -f $i.Name, [guid]::NewGuid().ToString('N').Substring(0, 8)
                Rename-Item -LiteralPath $i.FullName -NewName $aside -ErrorAction Stop
                $f = Get-Item -LiteralPath (Join-Path $i.DirectoryName $aside) -Force
                $f.Attributes = $f.Attributes -bor [IO.FileAttributes]::Hidden
                Write-Warning "$($i.FullName) is in use (is LawBridge running from it?), so it was renamed to $aside; a later build will delete it"
            }
            else { throw }
        }
    }
}

function Find-Iscc {
    $cmd = Get-Command ISCC.exe -ErrorAction SilentlyContinue
    if ($cmd) { return $cmd.Source }
    # Default locations of a per-user and a machine-wide install.
    foreach ($base in @("$env:LOCALAPPDATA\Programs", ${env:ProgramFiles(x86)}, $env:ProgramFiles)) {
        if (-not $base) { continue }
        $p = Join-Path $base 'Inno Setup 6\ISCC.exe'
        if (Test-Path -LiteralPath $p) { return $p }
    }
}

Push-Location $root
try {
    if (-not $Version) {
        # Computed before ErrorActionPreference=Stop: in Windows PowerShell 5.1
        # any stderr from a native command would otherwise abort the script.
        $Version = & git describe --tags --always --dirty 2>$null
        if (-not $Version) { $Version = 'dev' }
    }
    $ErrorActionPreference = 'Stop'

    # File names and the installer use "0.1.0" for a tag "v0.1.0"; any other
    # version (such as a commit hash) is used as is. Windows version info
    # needs four numbers: 0.1.0.0, or 0.0.0.0 without a version tag.
    $appVersion = $Version -replace '^v(?=\d)', ''
    if ($appVersion -notmatch '^[0-9A-Za-z][0-9A-Za-z._+-]*$') { throw "unusable version '$Version'" }
    $versionInfo = '0.0.0.0'
    if ($appVersion -match '^(\d+)\.(\d+)\.(\d+)') {
        $versionInfo = '{0}.{1}.{2}.0' -f $Matches[1], $Matches[2], $Matches[3]
    }

    $dist = Join-Path $root 'dist'
    Clear-Dist $dist
    $portable = Join-Path $dist 'LawBridge'
    $cliDir = Join-Path $dist 'cli'
    New-Item -ItemType Directory -Force $portable, $cliDir | Out-Null

    $saved = @{ GOOS = $env:GOOS; GOARCH = $env:GOARCH; CGO_ENABLED = $env:CGO_ENABLED }
    $env:CGO_ENABLED = '0'
    $setVersion = "-X github.com/lawless0910/LawBridge/internal/buildinfo.Version=$Version"
    $built = @()
    $notices = $null
    try {
        foreach ($t in $Targets) {
            $os, $arch = $t.Split('/')
            $env:GOOS = $os
            $env:GOARCH = $arch
            $ext = ''
            if ($os -eq 'windows') { $ext = '.exe' }

            $out = Join-Path $cliDir "lawbridge-cli-$os-$arch$ext"
            & go build -trimpath -ldflags "-s -w $setVersion" -o $out ./cmd/lawbridge
            if ($LASTEXITCODE -ne 0) { throw "CLI build failed for $t" }
            $built += $out
            Write-Host "built $out"

            # The desktop app: Windows x64 and Arm64 (Wails needs cgo on other
            # OSes; the installer supports no other Windows architecture).
            $guiDir = @{ amd64 = $portable; arm64 = (Join-Path $portable 'ARM64') }[$arch]
            if ($os -eq 'windows' -and $guiDir) {
                New-Item -ItemType Directory -Force $guiDir | Out-Null
                $out = Join-Path $guiDir 'LawBridge.exe'
                & go build -tags desktop,production -trimpath -ldflags "-s -w -H windowsgui $setVersion" -o $out ./cmd/lawbridge-gui
                if ($LASTEXITCODE -ne 0) { throw "desktop app build failed for $t" }
                $built += $out
                Write-Host "built $out"
                if (-not $notices) { $notices = Get-Notices }
            }
        }
    }
    finally {
        foreach ($k in $saved.Keys) { Set-Item "env:$k" -Value $saved[$k] -ErrorAction SilentlyContinue }
        if (-not $saved.GOOS) { Remove-Item env:GOOS -ErrorAction SilentlyContinue }
        if (-not $saved.GOARCH) { Remove-Item env:GOARCH -ErrorAction SilentlyContinue }
        if (-not $saved.CGO_ENABLED) { Remove-Item env:CGO_ENABLED -ErrorAction SilentlyContinue }
    }

    if ($notices) {
        Write-WindowsText (Join-Path $portable 'THIRD_PARTY_NOTICES.txt') $notices
        Write-WindowsText (Join-Path $portable 'README.txt') ([IO.File]::ReadAllText((Join-Path $root 'installer\portable-readme.txt')))
        if (-not $Iscc) { $Iscc = Find-Iscc }
        if ($Iscc) {
            $setupDir = Join-Path $dist 'LawBridge-Setup'
            New-Item -ItemType Directory -Force $setupDir | Out-Null
            & $Iscc /Q "/DAppVersion=$appVersion" "/DVersionInfo=$versionInfo" "/DAppDir=$portable" "/O$setupDir" (Join-Path $root 'installer\LawBridge.iss')
            if ($LASTEXITCODE -ne 0) { throw 'installer build failed' }
            $setupName = "LawBridge-Setup-$appVersion.exe"
            $out = Join-Path $setupDir $setupName
            $built += $out
            Write-Host "built $out"

            # The guide names the installer and gives its checksum in the
            # upper case that Get-FileHash prints.
            $guide = [IO.File]::ReadAllText((Join-Path $root 'installer\setup-guide.txt'))
            $guide = $guide.Replace('{version}', $appVersion).Replace('{setup}', $setupName).Replace('{sha256}', (Get-FileHash -LiteralPath $out -Algorithm SHA256).Hash.ToUpper())
            if ($guide -match '\{\w+\}') { throw "unknown placeholder $($Matches[0]) in installer\setup-guide.txt" }
            Write-WindowsText (Join-Path $setupDir 'HUONG-DAN-SU-DUNG.txt') $guide
        }
        else {
            Write-Warning 'Inno Setup 6 (ISCC.exe) not found, so no installer was built. Install it with: winget install JRSoftware.InnoSetup'
        }
    }
    elseif (-not (Get-ChildItem -LiteralPath $portable -Force)) {
        # No Windows desktop target. Keep the folder if it still holds an
        # exe set aside by Clear-Dist.
        Remove-Item -LiteralPath $portable
    }

    # Checksums so that a copied file can be verified on the target machine:
    #   Get-FileHash LawBridge.exe -Algorithm SHA256
    $sums = foreach ($f in $built) {
        '{0}  {1}' -f (Get-FileHash -LiteralPath $f -Algorithm SHA256).Hash.ToLower(), ($f.Substring($dist.Length + 1) -replace '\\', '/')
    }
    $sums | Set-Content -Encoding ascii (Join-Path $dist 'SHA256SUMS')
    Write-Host "version $Version; checksums in dist\SHA256SUMS"
}
finally {
    Pop-Location
}
