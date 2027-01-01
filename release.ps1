#requires -Version 7.3
# Run from a normal Windows PowerShell 7 terminal. The build never starts the app.
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
if (!$IsWindows -or (go env GOOS) -ne 'windows' -or (go env GOARCH) -ne 'amd64') {
    throw 'Use a native Windows amd64 Go toolchain.'
}

. (Join-Path $PSScriptRoot 'scripts/notices.ps1')

function Copy-Wintun {
    $cache = Join-Path $PSScriptRoot 'bin/wintun-0.14.1.zip'
    if (!(Test-Path -LiteralPath $cache)) {
        Invoke-WebRequest -Uri 'https://www.wintun.net/builds/wintun-0.14.1.zip' -OutFile $cache -TimeoutSec 60
    }
    if ((Get-FileHash -LiteralPath $cache -Algorithm SHA256).Hash -ne '07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51') {
        throw 'Wintun archive failed SHA-256 verification'
    }

    $archive = [IO.Compression.ZipFile]::OpenRead($cache)
    try {
        $entries = @{
            'wintun/bin/amd64/wintun.dll' = 'bin/wintun.dll'
            'wintun/LICENSE.txt' = 'bin/Wintun-LICENSE.txt'
        }
        foreach ($entry in $entries.Keys) {
            [IO.Compression.ZipFileExtensions]::ExtractToFile($archive.GetEntry($entry), (Join-Path $PSScriptRoot $entries[$entry]), $true)
        }
    } finally {
        $archive.Dispose()
    }
}

function New-ReleaseArchive([string]$destination) {
    $files = @(
        'bin/losute.exe', 'bin/wintun.dll', 'bin/Wintun-LICENSE.txt',
        'bin/THIRD-PARTY-NOTICES.txt', 'README.md'
    )
    $zip = [IO.Compression.ZipFile]::Open($destination, 'Create')
    try {
        foreach ($item in $files) {
            $path = Join-Path $PSScriptRoot $item
            [void][IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zip, $path, [IO.Path]::GetFileName($path), 'Optimal')
        }
    } finally {
        $zip.Dispose()
    }

    $zip = [IO.Compression.ZipFile]::OpenRead($destination)
    try {
        if ($zip.Entries.Count -ne $files.Count) { throw 'Wrong number of release files' }
        foreach ($item in $files) {
            $source = $zip.GetEntry([IO.Path]::GetFileName($item)).Open()
            try {
                $actual = (Get-FileHash -InputStream $source -Algorithm SHA256).Hash
            } finally {
                $source.Dispose()
            }
            if ((Get-FileHash -LiteralPath $item -Algorithm SHA256).Hash -ne $actual) {
                throw "Archive content mismatch for $item"
            }
        }
    } finally {
        $zip.Dispose()
    }
}

Push-Location -LiteralPath $PSScriptRoot
$previousCGO = $env:CGO_ENABLED
$previousVerify = $env:LOSUTE_VERIFY_DLL
$previousApp = $env:LOSUTE_VERIFY_APP
$staging = Join-Path $PSScriptRoot "bin/losute-$([guid]::NewGuid()).zip"
$verify = Join-Path $PSScriptRoot "bin/verify-$([guid]::NewGuid()).exe"
try {
    [void](New-Item -ItemType Directory -Force -Path 'bin')
    $env:CGO_ENABLED = '0'
    Copy-Wintun
    go generate ./cmd/losute
    npm.cmd --prefix web ci --no-audit --no-fund
    npm.cmd --prefix web run check
    npm.cmd --prefix web run build
    # Avoid picking up unrelated Go packages published inside web/node_modules.
    $packages = @('./cmd/...', './internal/...', './pkg/...', './web')
    go vet @packages
    go test -count=1 @packages
    $link = '-s -w -H=windowsgui'
    if ($env:GITHUB_REF_NAME -cmatch '^v([0-9]+\.[0-9]+\.[0-9]+)$') {
        $link += " -X losute/internal/update.Version=$($Matches[1])"
    }
    go build -trimpath -ldflags $link -o bin/losute.exe ./cmd/losute

    $env:LOSUTE_VERIFY_APP = Join-Path $PSScriptRoot 'bin/losute.exe'
    go test ./internal/desktop -count=1 -run '^TestPackagedApp$' -v
    go test -c -o $verify ./internal/vnet
    $env:LOSUTE_VERIFY_DLL = '1'
    & $verify '-test.run=^TestPackagedDLL$' '-test.v'

    Write-LosuteNotices './cmd/losute' (Join-Path $PSScriptRoot 'bin/THIRD-PARTY-NOTICES.txt')
    New-ReleaseArchive $staging
    $final = Join-Path $PSScriptRoot 'bin/Losute-Windows-amd64.zip'
    Move-Item -LiteralPath $staging -Destination $final -Force
    Get-FileHash -LiteralPath $final -Algorithm SHA256
} finally {
    foreach ($path in $verify, $staging) {
        if (Test-Path -LiteralPath $path -PathType Leaf) { Remove-Item -LiteralPath $path }
    }
    $env:CGO_ENABLED = $previousCGO
    $env:LOSUTE_VERIFY_DLL = $previousVerify
    $env:LOSUTE_VERIFY_APP = $previousApp
    Pop-Location
}
