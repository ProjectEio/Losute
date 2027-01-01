#requires -Version 7.3
[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [ValidatePattern('^[0-9]+\.[0-9]+\.[0-9]+$')]
    [string]$Version,
    [string]$Sdk = $env:ANDROID_HOME
)

$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
$tools = Join-Path $Sdk 'build-tools/36.0.0'
$bin = Join-Path $PSScriptRoot '../bin'
$unsigned = Join-Path $bin 'Losute-Android-arm64-unsigned.apk'
$signed = Join-Path $bin 'Losute-Android-arm64.apk'
$fingerprint = 'e1ded34165e7b8a2b78e7be0231174919e50ec87989dc46a6e2273eb190527de'

if (!$env:ANDROID_KEYSTORE_BASE64 -or !$env:ANDROID_KEYSTORE_PASSWORD) {
    throw 'Missing Android release signing credentials.'
}
$manifest = & "$tools/aapt.exe" dump badging $unsigned
if ($manifest[0] -notlike "package: name='app.losute' *versionName='$Version' *" -or
    $manifest -contains 'application-debuggable') {
    throw 'Unexpected Android package, version or debug flag.'
}

$keystore = Join-Path ([IO.Path]::GetTempPath()) "losute-$([guid]::NewGuid()).p12"
try {
    [IO.File]::WriteAllBytes($keystore, [Convert]::FromBase64String($env:ANDROID_KEYSTORE_BASE64))
    & "$tools/apksigner.bat" sign --ks $keystore --ks-key-alias losute --ks-type PKCS12 `
        --ks-pass env:ANDROID_KEYSTORE_PASSWORD --v4-signing-enabled false --out $signed $unsigned
} finally {
    if (Test-Path -LiteralPath $keystore) { Remove-Item -LiteralPath $keystore -Force }
}

& "$tools/zipalign.exe" -c -P 16 4 $signed
$info = & "$tools/apksigner.bat" verify --verbose --print-certs $signed
if ($info -notcontains "Signer #1 certificate SHA-256 digest: $fingerprint" -or
    $info -notcontains 'Number of signers: 1') {
    throw 'Unexpected APK signing certificate.'
}
$info
Get-FileHash -LiteralPath $signed -Algorithm SHA256
