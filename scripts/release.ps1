# Publishes a release of LawOps on GitHub, which is where users download it
# and where the app looks for updates (internal/update).
#
# Usage, from a clean, pushed main branch:
#   powershell -ExecutionPolicy Bypass -File scripts\release.ps1 -Version 0.2.0
#   powershell -ExecutionPolicy Bypass -File scripts\release.ps1 -Version 0.2.0 -NotesFile notes.md
#
# Without -NotesFile the release text lists the commits since the previous
# release; the first release needs -NotesFile. The text is shown to users in
# the app's update dialog, so write it for them (Vietnamese).
#
# Steps: check the repository, build with the version stamped in
# (scripts\build.ps1), zip the portable folder, then create the release and
# its tag v<version> on GitHub at the current commit, with these files:
#   LawOps-Setup-<version>.exe      installer (what the app updates with)
#   LawOps-<version>-portable.zip   portable folder
#   lawops-cli-windows-<arch>.exe   command-line tool
#   HUONG-DAN-SU-DUNG.txt           user guide
#   SHA256SUMS                      checksums; the app checks the installer
#                                   against it before running it
param(
    [Parameter(Mandatory = $true)][string]$Version,
    [string]$NotesFile
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

# Runs a native command whose failure is an answer (exit code, stderr
# dropped): with ErrorActionPreference Stop, PowerShell 5.1 would throw on
# its stderr.
function Invoke-Quiet([scriptblock]$Block) {
    $old = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try { & $Block 2>$null } catch { $null } finally { $ErrorActionPreference = $old }
}

function Stop-Release([string]$Message) {
    Write-Host "release: $Message" -ForegroundColor Red
    exit 1
}

$v = $Version -replace '^v', ''
if ($v -notmatch '^\d+\.\d+\.\d+$') { Stop-Release "version must look like 0.2.0, not '$Version'" }
$tag = "v$v"

if (-not (Get-Command gh -ErrorAction SilentlyContinue)) {
    $env:Path += ';C:\Program Files\GitHub CLI'
    if (-not (Get-Command gh -ErrorAction SilentlyContinue)) { Stop-Release 'GitHub CLI (gh) not found' }
}

# The release must be exactly a commit that is on GitHub.
if (git status --porcelain) { Stop-Release 'there are uncommitted changes' }
if ((git rev-parse --abbrev-ref HEAD) -ne 'main') { Stop-Release 'not on the main branch' }
git fetch -q origin main --tags
if ($LASTEXITCODE -ne 0) { Stop-Release 'git fetch failed' }
$commit = git rev-parse HEAD
if ($commit -ne (git rev-parse origin/main)) { Stop-Release 'main is not pushed (or is behind origin/main)' }
if (git tag --list $tag) { Stop-Release "tag $tag already exists" }

# Versions only go up: the app updates to the highest one.
$latest = Invoke-Quiet { gh release view --json tagName --jq .tagName }
if ($latest) {
    $old = [version]($latest -replace '^v', '')
    if ([version]$v -le $old) { Stop-Release "$tag is not newer than the latest release $latest" }
}

# Release text.
$notes = Join-Path $env:TEMP "lawops-release-$v.md"
if ($NotesFile) {
    if (-not (Test-Path -LiteralPath $NotesFile)) { Stop-Release "no file $NotesFile" }
    Copy-Item -LiteralPath $NotesFile $notes -Force
}
else {
    $prev = Invoke-Quiet { git describe --tags --abbrev=0 --match 'v[0-9]*' HEAD }
    if (-not $prev) { Stop-Release 'the first release needs -NotesFile' }
    $lines = git log --format='- %s' "$prev..HEAD"
    if (-not $lines) { Stop-Release "no commits since $prev" }
    $text = "Thay đổi từ $prev`n`n" + ($lines -join "`n") + "`n"
    [IO.File]::WriteAllText($notes, $text, (New-Object System.Text.UTF8Encoding $false))
}

# Build with the version stamped in, as the tag will be.
& powershell -ExecutionPolicy Bypass -File (Join-Path $root 'scripts\build.ps1') -Version $tag
if ($LASTEXITCODE -ne 0) { Stop-Release 'build failed' }
$dist = Join-Path $root 'dist'
$setup = Join-Path $dist "LawOps-Setup\LawOps-Setup-$v.exe"
if (-not (Test-Path -LiteralPath $setup)) { Stop-Release "no $setup (is Inno Setup installed?)" }

$zip = Join-Path $dist "LawOps-$v-portable.zip"
Remove-Item -LiteralPath $zip -ErrorAction SilentlyContinue
Compress-Archive -Path (Join-Path $dist 'LawOps') -DestinationPath $zip
$sums = Join-Path $dist 'SHA256SUMS'
Add-Content -LiteralPath $sums -Encoding ascii -Value ('{0}  {1}' -f (Get-FileHash -LiteralPath $zip -Algorithm SHA256).Hash.ToLower(), (Split-Path -Leaf $zip))

$files = @(
    $setup,
    $zip,
    (Join-Path $dist 'cli\lawops-cli-windows-amd64.exe'),
    (Join-Path $dist 'cli\lawops-cli-windows-arm64.exe'),
    (Join-Path $dist 'LawOps-Setup\HUONG-DAN-SU-DUNG.txt'),
    $sums
)
foreach ($f in $files) { if (-not (Test-Path -LiteralPath $f)) { Stop-Release "missing $f" } }

# gh creates the tag on GitHub at this commit along with the release.
gh release create $tag --target $commit --title "LawOps $v" --notes-file $notes @files
if ($LASTEXITCODE -ne 0) { Stop-Release 'creating the release failed; nothing was tagged if no release appeared' }
git fetch -q origin --tags
Remove-Item -LiteralPath $notes -ErrorAction SilentlyContinue
Write-Host "Released $tag : https://github.com/lawless0910/LawOps/releases/tag/$tag"
