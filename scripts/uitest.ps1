# Runs the desktop UI tests (cmd/lawops-gui/uitest) in headless Microsoft
# Edge against the real frontend, with a stand-in for the Go side. Edge ships
# with Windows 10/11; nothing else is needed.
#
# Usage:
#   powershell -ExecutionPolicy Bypass -File scripts\uitest.ps1
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot

$edge = @(
    "${env:ProgramFiles(x86)}\Microsoft\Edge\Application\msedge.exe",
    "$env:ProgramFiles\Microsoft\Edge\Application\msedge.exe"
) | Where-Object { Test-Path $_ } | Select-Object -First 1
if (-not $edge) { throw 'Microsoft Edge not found' }

$work = Join-Path ([System.IO.Path]::GetTempPath()) ('lawops-uitest-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory $work | Out-Null
$failed = 0
try {
    # Serve a copy of the frontend with the stand-in and the tests loaded
    # before the app's own (deferred) scripts.
    $site = Join-Path $work 'site'
    Copy-Item -Recurse (Join-Path $root 'cmd\lawops-gui\frontend') $site
    Copy-Item (Join-Path $root 'cmd\lawops-gui\uitest\*.js') $site
    $index = Join-Path $site 'index.html'
    $html = [System.IO.File]::ReadAllText($index)
    $tag = '<script src="vendor/xterm/xterm.js" defer></script>'
    if (-not $html.Contains($tag)) { throw "index.html no longer loads xterm.js the way this script expects" }
    $html = $html.Replace($tag, "<script src=`"mock.js`"></script>`n<script src=`"tests.js`"></script>`n$tag")
    [System.IO.File]::WriteAllText($index, $html, (New-Object System.Text.UTF8Encoding($false)))

    $dump = Join-Path $work 'dom.html'
    $edgeArgs = @(
        '--headless=new', '--disable-gpu', '--no-first-run', '--no-default-browser-check', '--disable-extensions',
        '--disable-popup-blocking', # tool windows pop out with window.open
        ('"--user-data-dir={0}"' -f (Join-Path $work 'profile')),
        '--window-size=1280,800', '--virtual-time-budget=60000', '--dump-dom',
        ('"{0}"' -f ([System.Uri]$index).AbsoluteUri)
    )
    Start-Process -FilePath $edge -ArgumentList $edgeArgs -Wait -WindowStyle Hidden -RedirectStandardOutput $dump
    $dom = [System.IO.File]::ReadAllText($dump)
    if ($dom -match '(?s)<pre id="uitest-page-error">(.*?)</pre>') {
        Write-Host ('page error: ' + [System.Net.WebUtility]::HtmlDecode($Matches[1]))
    }
    if ($dom -notmatch '(?s)<pre id="uitest-results">(.*?)</pre>') {
        throw 'the page produced no test results (did a script fail to load?)'
    }
    $results = [System.Net.WebUtility]::HtmlDecode($Matches[1]) | ConvertFrom-Json
    foreach ($r in $results) {
        if ($r.ok) {
            Write-Host "PASS  $($r.name)"
        }
        else {
            $failed++
            Write-Host "FAIL  $($r.name)"
            Write-Host "      $($r.err)"
        }
    }
    Write-Host ('{0} passed, {1} failed' -f ($results.Count - $failed), $failed)
}
finally {
    Remove-Item -Recurse -Force $work -ErrorAction SilentlyContinue
}
if ($failed -gt 0) { exit 1 }
