#requires -Version 7.3
[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [ValidatePattern('^(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})$')]
    [string]$Version,
    [string]$Directory = (Join-Path $PSScriptRoot '../bin'),
    [string]$Registry = (Join-Path $PSScriptRoot '../registry/servers')
)

$ErrorActionPreference = 'Stop'
$assets = [ordered]@{}
foreach ($name in 'Losute-Android-arm64.apk', 'Losute-Windows-amd64.zip') {
    $file = Get-Item -LiteralPath (Join-Path $Directory $name)
    if ($file.Length -lt 1 -or $file.Length -gt 256MB) { throw "Invalid size for $name" }
    $assets[$name] = [ordered]@{
        size = $file.Length
        sha256 = (Get-FileHash -LiteralPath $file.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
    }
}

$catalog = Get-Content -Raw -LiteralPath (Join-Path $Registry 'catalog.json') | ConvertFrom-Json
$servers = @(foreach ($node in $catalog.servers) {
    if ($node.id -cnotmatch '^[a-z0-9][a-z0-9-]{0,23}$') { throw 'Invalid node identifier' }
    $public = [IO.File]::ReadAllText((Join-Path $Registry "$($node.id)/public.pem")).Replace("`r", '').Trim()
    if ($public -cnotmatch '^-----BEGIN PUBLIC KEY-----\nMCowBQYDK2VwAyEA[A-Za-z0-9+/]{43}=\n-----END PUBLIC KEY-----$') { throw 'Expected an Ed25519 public key' }
    [ordered]@{ id = $node.id; publicKey = $public; endpoints = @($node.endpoints) }
})
if (!$servers.Count -or $servers.Count -gt 24 -or ($servers.id | Sort-Object -Unique).Count -ne $servers.Count) { throw 'Invalid registry' }
# The entire payload, including mirror order, is authenticated as compact UTF-8.
$payload = [ordered]@{
    schema = 2
    project = 'ProjectEio/Losute'
    version = $Version
    issuedAt = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
    mirrors = @($catalog.mirrors)
    servers = $servers
    assets = $assets
} | ConvertTo-Json -Depth 5 -Compress
$bytes = [Text.Encoding]::UTF8.GetBytes("Losute/update/v2`n$payload")
$store = [Convert]::FromBase64String($env:ANDROID_KEYSTORE_BASE64)
$flags = [Security.Cryptography.X509Certificates.X509KeyStorageFlags]::EphemeralKeySet
$cert = [Security.Cryptography.X509Certificates.X509Certificate2]::new($store, $env:ANDROID_KEYSTORE_PASSWORD, $flags)
try {
    $hash = [Security.Cryptography.HashAlgorithmName]::SHA256
    if ($cert.GetCertHashString($hash) -ne 'E1DED34165E7B8A2B78E7BE0231174919E50EC87989DC46A6E2273EB190527DE') {
        throw 'Unexpected APK signing certificate'
    }
    $key = [Security.Cryptography.X509Certificates.RSACertificateExtensions]::GetRSAPrivateKey($cert)
    $padding = [Security.Cryptography.RSASignaturePadding]::Pss
    $signed = $key.SignData($bytes, $hash, $padding)
    if (!$key.VerifyData($bytes, $signed, $hash, $padding)) { throw 'Invalid update signature' }
    $result = '{"payload":' + $payload + ',"signature":"' + [Convert]::ToBase64String($signed) + '"}'
    $json = [Text.Encoding]::UTF8.GetBytes($result + "`n")
    if ($json.Length -gt 16384) { throw 'Directory too large' }
    $file = [IO.File]::Create((Join-Path $Directory 'LosuteApplication.zip'))
    try {
        $archive = [IO.Compression.ZipArchive]::new($file, [IO.Compression.ZipArchiveMode]::Create)
        $entry = $archive.CreateEntry('update.json').Open()
        try { $entry.Write($json, 0, $json.Length) } finally { $entry.Dispose() }
    } finally {
        if ($archive) { $archive.Dispose() }
        $file.Dispose()
    }
} finally {
    if ($key) { $key.Dispose() }
    $cert.Dispose()
    [Array]::Clear($store, 0, $store.Length)
}
