#requires -Version 7.3
[CmdletBinding()]
param(
    [switch]$Go,
    [switch]$Web,
    [switch]$Android,
    [switch]$Fix,
    [string]$Sdk = $env:ANDROID_HOME,
    [string]$Gradle
)

$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true

$all = -not ($Go -or $Web -or $Android)
$runGo = $all -or $Go
$runWeb = $all -or $Web
$runAndroid = $all -or $Android

function Resolve-GolangciLint {
    $cmd = Get-Command golangci-lint -ErrorAction SilentlyContinue
    if ($cmd) { return $cmd.Source }
    $gopath = (go env GOPATH).Trim()
    $exe = if ($IsWindows) { 'golangci-lint.exe' } else { 'golangci-lint' }
    $candidate = Join-Path $gopath 'bin' $exe
    if (Test-Path -LiteralPath $candidate -PathType Leaf) { return $candidate }
    throw "golangci-lint not found. Install it with: go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0"
}

Push-Location -LiteralPath (Join-Path $PSScriptRoot '..')
try {
    if ($runGo) {
        Write-Host '==> Go lint (golangci-lint + architecture boundaries)' -ForegroundColor Cyan
        $golangci = Resolve-GolangciLint
        $args = @('run')
        if ($Fix) { $args += '--fix' }
        # web/node_modules may itself contain Go sources. Only lint the embedded UI package.
        & $golangci @args './cmd/...' './internal/...' './pkg/...' './web'

        $prevGOOS = $env:GOOS
        $prevGOARCH = $env:GOARCH
        $prevCGO = $env:CGO_ENABLED
        try {
            $env:GOOS = 'linux'
            $env:GOARCH = 'amd64'
            $env:CGO_ENABLED = '0'
            & $golangci @args './internal/...' './pkg/...' './web'
        } finally {
            $env:GOOS = $prevGOOS
            $env:GOARCH = $prevGOARCH
            $env:CGO_ENABLED = $prevCGO
        }
        go test -count=1 ./internal/architecture
    }

    if ($runWeb) {
        Write-Host '==> Web lint (tsc + eslint + import boundaries + prettier)' -ForegroundColor Cyan
        $npm = if ($IsWindows) { 'npm.cmd' } else { 'npm' }
        if ($Fix) {
            & $npm --prefix web run lint:fix
            & $npm --prefix web run format
        }
        & $npm --prefix web run check
    }

    if ($runAndroid) {
        if (!$Sdk) { $Sdk = $env:ANDROID_SDK_ROOT }
        if (!$Sdk -and $Android) {
            throw 'Set ANDROID_HOME / ANDROID_SDK_ROOT or pass -Sdk to run Android lint.'
        }
        if (!$Sdk) {
            Write-Host '==> Android lint skipped (set ANDROID_HOME or pass -Sdk to enable)' -ForegroundColor Yellow
        } else {
            Write-Host '==> Android lint (:app:lintDebug)' -ForegroundColor Cyan
            $prevSdk = $env:ANDROID_HOME
            try {
                $env:ANDROID_HOME = (Resolve-Path -LiteralPath $Sdk).Path
                if (!$Gradle) {
                    $wrapperName = if ($IsWindows) { 'gradlew.bat' } else { 'gradlew' }
                    $wrapper = Join-Path (Get-Location) 'android' $wrapperName
                    if (Test-Path -LiteralPath $wrapper) { $Gradle = $wrapper }
                    else { $Gradle = (Get-Command ($IsWindows ? 'gradle.bat' : 'gradle') -ErrorAction Stop).Source }
                }
                & $Gradle -p android --console=plain :app:lintDebug -x checkLosuteCore
            } finally {
                $env:ANDROID_HOME = $prevSdk
            }
        }
    }

    Write-Host 'All selected lint checks passed.' -ForegroundColor Green
} finally {
    Pop-Location
}
