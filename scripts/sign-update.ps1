#requires -Version 7.3
[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [ValidatePattern('^(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})$')]
    [string]$Version,
    [string]$Directory = (Join-Path $PSScriptRoot '../bin')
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

# The entire payload, including mirror order, is authenticated as compact UTF-8.
$payload = [ordered]@{
    schema = 1
    project = 'ProjectEio/Losute'
    version = $Version
    issuedAt = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
    mirrors = @('https://gh-proxy.com', 'https://gh-proxy.org', 'https://ghproxy.monkeyray.net', 'https://cdn.gh-proxy.org')
    assets = $assets
} | ConvertTo-Json -Depth 5 -Compress
$bytes = [Text.Encoding]::UTF8.GetBytes("Losute/update/v1`n$payload")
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
    [IO.File]::WriteAllText((Join-Path $Directory 'update.json'), $result + "`n")
} finally {
    if ($key) { $key.Dispose() }
    $cert.Dispose()
    [Array]::Clear($store, 0, $store.Length)
}
