<#
.SYNOPSIS
  Builds a V-Chat release for Windows: vchat.exe, its signature, the installer
  and the portable zip, all in the dist folder.

.DESCRIPTION
  Does locally what the GitHub release workflow does:
    1. embeds the icon and version details into the program,
    2. builds dist\vchat.exe (64-bit Windows, no console window),
    3. signs it with your release key, so installed copies accept it as a
       network update (skipped without -Key: the build then never updates
       itself),
    4. builds dist\V-Chat-Setup-<version>.exe with Inno Setup 6 (skipped if
       Inno Setup is not installed),
    5. builds dist\V-Chat-<version>-portable-windows-amd64.zip.

  Needs Go (https://go.dev/dl) and, for the installer, Inno Setup 6
  (https://jrsoftware.org/isdl.php). Build each version in one place only:
  here, or by pushing a tag to GitHub.

.PARAMETER Version
  The version to build, e.g. 0.4.1 (or 0.4.1-rc1).

.PARAMETER Key
  The private key file made by "vchat-release keygen". Defaults to the
  VCHAT_RELEASE_KEY_FILE environment variable.

.PARAMETER Test
  Run the tests first, and stop if they fail.

.PARAMETER SkipInstaller
  Do not build the installer.

.PARAMETER SkipPortable
  Do not build the portable zip.

.PARAMETER Iscc
  Path to ISCC.exe, if Inno Setup is not in its usual place.

.EXAMPLE
  .\build.ps1 0.4.1 -Key D:\Keys\vchat-release.key

.EXAMPLE
  .\build.ps1 0.4.1-test
  An unsigned test build.
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true, Position = 0)]
    [string]$Version,
    [string]$Key = $env:VCHAT_RELEASE_KEY_FILE,
    [switch]$Test,
    [switch]$SkipInstaller,
    [switch]$SkipPortable,
    [string]$Iscc
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

function Step([string]$text) { Write-Host "`n==> $text" -ForegroundColor Cyan }
function Warn([string]$text) { Write-Host "    warning: $text" -ForegroundColor Yellow }

# Runs a program and stops the build if it fails.
function Run([string]$exe, [string[]]$arguments) {
    & $exe @arguments
    if ($LASTEXITCODE -ne 0) { throw "$exe failed (exit code $LASTEXITCODE)" }
}

$Version = $Version.Trim().TrimStart('v')
if ($Version -notmatch '^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$') {
    throw "Version must look like 0.4.1 or 0.4.1-rc1, not '$Version'"
}
$fileVersion = ($Version -split '-')[0]   # Windows file versions are numbers only

if ($Key -and -not (Test-Path -LiteralPath $Key -PathType Leaf)) {
    throw "Key file not found: $Key"
}
if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    throw 'Go is not installed (or not on PATH). Get it from https://go.dev/dl'
}

$root = $PSScriptRoot
$dist = Join-Path $root 'dist'
$exe = Join-Path $dist 'vchat.exe'
$sig = "$exe.sig"
$setup = Join-Path $dist "V-Chat-Setup-$Version.exe"
$zip = Join-Path $dist "V-Chat-$Version-portable-windows-amd64.zip"

Push-Location $root
$saved = @{ GOOS = $env:GOOS; GOARCH = $env:GOARCH; CGO_ENABLED = $env:CGO_ENABLED }
try {
    Write-Host "Building V-Chat $Version ($(go version))"
    New-Item -ItemType Directory -Force $dist | Out-Null
    # A signature or package left from an earlier build must not be mixed in.
    foreach ($old in @($exe, $sig, $setup, $zip)) { Remove-Item -Force -ErrorAction SilentlyContinue $old }

    if ($Test) {
        Step 'Running the tests'
        Run go @('test', './...')
    }

    Step 'Embedding the icon and version details'
    Push-Location (Join-Path $root 'cmd/vchat')
    try {
        Run go @('run', 'github.com/tc-hib/go-winres@v0.3.3', 'simply',
            '--icon', 'winres/icon.png', '--manifest', 'gui',
            '--product-name', 'V-Chat', '--file-description', 'V-Chat LAN messenger',
            '--product-version', $fileVersion, '--file-version', $fileVersion,
            '--original-filename', 'vchat.exe', '--copyright', 'V-Chat contributors',
            '--arch', 'amd64', '--out', 'rsrc')
    } finally { Pop-Location }

    Step "Building $exe"
    $env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
    try {
        Run go @('build', '-trimpath',
            '-ldflags', "-s -w -H=windowsgui -X github.com/Jeffiston/V-Chat/internal/core.Version=$Version",
            '-o', $exe, './cmd/vchat')
    } finally {
        # Put GOOS & co. back, so "go run" below builds tools for this PC.
        foreach ($name in $saved.Keys) {
            if ($null -eq $saved[$name]) { Remove-Item "env:$name" -ErrorAction SilentlyContinue }
            else { Set-Item "env:$name" $saved[$name] }
        }
    }

    if ($Key) {
        Step 'Signing for network updates'
        Run go @('run', './cmd/vchat-release', 'sign', '-key', $Key, '-version', $Version, '-platform', 'windows-amd64', $exe)
        Run go @('run', './cmd/vchat-release', 'verify', $exe)
    } else {
        Step 'Signing for network updates: skipped'
        Warn 'no -Key given: this build is unsigned and will not update itself (or others) over the network.'
    }

    if ($SkipInstaller) {
        Step 'Installer: skipped (-SkipInstaller)'
    } else {
        if (-not $Iscc) {
            $candidates = @()
            if (${env:ProgramFiles(x86)}) { $candidates += Join-Path ${env:ProgramFiles(x86)} 'Inno Setup 6/ISCC.exe' }
            if ($env:ProgramFiles) { $candidates += Join-Path $env:ProgramFiles 'Inno Setup 6/ISCC.exe' }
            if ($env:LOCALAPPDATA) { $candidates += Join-Path $env:LOCALAPPDATA 'Programs/Inno Setup 6/ISCC.exe' }
            $Iscc = $candidates | Where-Object { Test-Path -LiteralPath $_ } | Select-Object -First 1
            if (-not $Iscc) {
                $found = Get-Command iscc -ErrorAction SilentlyContinue
                if ($found) { $Iscc = $found.Source }
            }
        }
        if ($Iscc) {
            Step "Building the installer"
            Run $Iscc @('/Qp', "/DAppVersion=$Version", "/DSourceExe=$exe", (Join-Path $root 'installer/vchat.iss'))
        } else {
            Step 'Installer: skipped'
            Warn 'Inno Setup 6 was not found. Install it from https://jrsoftware.org/isdl.php, or pass -Iscc <path to ISCC.exe>.'
        }
    }

    if ($SkipPortable) {
        Step 'Portable zip: skipped (-SkipPortable)'
    } else {
        Step 'Building the portable zip'
        Run go @('run', './cmd/vchat-release', 'portable', '-out', $zip, $exe)
    }

    Step 'Done'
    Get-Item -ErrorAction SilentlyContinue @($exe, $sig, $setup, $zip) | ForEach-Object {
        $hash = (Get-FileHash -Algorithm SHA256 -LiteralPath $_.FullName).Hash.ToLower()
        '    {0,-48} {1,10:N0} bytes  sha256 {2}' -f $_.Name, $_.Length, $hash
    }
    if (-not $Key) { Warn 'unsigned build: fine for testing, but sign real releases (-Key).' }
} finally {
    Pop-Location
}
