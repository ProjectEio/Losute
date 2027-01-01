#requires -Version 7.3
[CmdletBinding()]
param(
    [string]$Sdk = $env:ANDROID_HOME,
    [string]$Ndk = $env:ANDROID_NDK_HOME,
    [string]$Adb,
    [string]$Gradle,
    [ValidatePattern('^[0-9]+\.[0-9]+\.[0-9]+$')]
    [string]$ReleaseVersion,
    [switch]$Offline,
    [switch]$UsbTest,
    [switch]$NativeUDP4,
    [switch]$NativeUDP6,
    [switch]$NativeTCP6,
    [switch]$NativeTCP4,
    [switch]$Install
)

$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
if ($NativeTCP6 -or $NativeTCP4 -or $NativeUDP4 -or $NativeUDP6) { $UsbTest = $true }
if ($ReleaseVersion -and ($UsbTest -or $Install)) { throw 'USB tests and install require a debug build.' }
if (!$IsWindows) { throw 'Use Windows PowerShell 7 and an Android SDK for Windows.' }
if (!$Sdk) { $Sdk = $env:ANDROID_SDK_ROOT }
if (!$Sdk) { throw 'Set ANDROID_HOME or pass -Sdk.' }
$Sdk = (Resolve-Path -LiteralPath $Sdk).Path
if (!$Ndk) { $Ndk = Join-Path $Sdk 'ndk/28.2.13676358' }
if (!$Adb) { $Adb = Join-Path $Sdk 'platform-tools/adb.exe' }
$tools = Join-Path $Sdk 'build-tools/36.0.0'
$clang = (Resolve-Path -LiteralPath (Join-Path $Ndk 'toolchains/llvm/prebuilt/windows-x86_64/bin/clang.exe')).Path
$target = 'arm64-v8a'
# Pion uses anet's Android interface enumeration, which requires -checklinkname=0.
$link = '-s -w -checklinkname=0 -extldflags=-Wl,-z,max-page-size=16384'
if ($ReleaseVersion) { $link += " -X losute/internal/update.Version=$ReleaseVersion" }
. (Join-Path $PSScriptRoot 'scripts/notices.ps1')

function Test-LosuteUsb([string]$Package, [string]$Filter) {
    $name = $Package.Replace('/', '-')
    $test = "bin/$name-arm64.test"
    $remote = "/data/local/tmp/losute-$name-$([guid]::NewGuid().ToString('N'))"
    go test -tags usbtest -c -ldflags $link -o $test "./internal/$Package"
    & $Adb -d push $test $remote
    try {
        & $Adb -d shell chmod 700 $remote
        & $Adb -d shell "$remote -test.timeout=60s -test.v -test.run='$Filter'"
        if ($Package -eq 'direct') {
            $env:LOSUTE_USB_ADB = $Adb
            $env:LOSUTE_USB_TEST = $remote
            $env:GOOS = 'windows'
            $env:GOARCH = 'amd64'
            $env:CGO_ENABLED = '0'
            go test -tags usbtest -count=1 -timeout=60s -run '^TestUSBNetwork$' -v ./internal/direct
            if ($NativeUDP4) {
                $env:LOSUTE_USB_UDP4 = '1'
                go test -tags usbtest -count=1 -timeout=75s -run '^TestUSBNativeUDP4$' -v ./internal/direct
            }
            if ($NativeUDP6) {
                $env:LOSUTE_USB_UDP6 = '1'
                go test -tags usbtest -count=1 -timeout=75s -run '^TestUSBNativeUDP6$' -v ./internal/direct
            }
            if ($NativeTCP6) {
                $env:LOSUTE_USB_NATIVE6 = '1'
                go test -tags usbtest -count=1 -timeout=65s -run '^TestUSBNativeTCP6$' -v ./internal/direct
            }
            if ($NativeTCP4) {
                $env:LOSUTE_USB_NATIVE4 = '1'
                go test -tags usbtest -count=1 -timeout=70s -run '^TestUSBNativeTCP4$' -v ./internal/direct
            }
        }
    } finally {
        & $Adb -d shell rm -f $remote
    }
}

$previous = @{}
foreach ($name in 'GOOS','GOARCH','CGO_ENABLED','CC','ANDROID_HOME','LOSUTE_USB_ADB','LOSUTE_USB_TEST','LOSUTE_USB_NATIVE6','LOSUTE_USB_NATIVE4','LOSUTE_USB_UDP4','LOSUTE_USB_UDP6') {
    $previous[$name] = [Environment]::GetEnvironmentVariable($name)
}
Push-Location -LiteralPath $PSScriptRoot
try {
    $env:ANDROID_HOME = $Sdk
    $env:GOOS = 'android'
    $env:GOARCH = 'arm64'
    $env:CGO_ENABLED = '1'
    $env:CC = '"' + $clang + '" --target=aarch64-linux-android26'
    $native = "android/app/build/native/$target"
    $assets = 'android/app/build/notices'
    foreach ($dir in 'bin',$native,$assets) { [void](New-Item -ItemType Directory -Force -Path $dir) }
    $network = @()
    if ($Offline) { $network += '--offline' }
    npm.cmd --prefix web ci --no-audit --no-fund @network
    npm.cmd --prefix web run check
    npm.cmd --prefix web run build
    go build -trimpath -buildmode=c-shared -ldflags $link -o "$native/liblosute.so" ./cmd/losute-android
    Write-LosuteNotices './cmd/losute-android' (Join-Path $PSScriptRoot $assets 'THIRD-PARTY-NOTICES.txt')
    if (!$Gradle) {
        $wrapper = Join-Path $PSScriptRoot 'android/gradlew.bat'
        if (Test-Path -LiteralPath $wrapper) { $Gradle = $wrapper }
        else { $Gradle = (Get-Command gradle.bat -ErrorAction Stop).Source }
    }
    if ($ReleaseVersion) {
        $apk = 'android/app/build/outputs/apk/release/app-release-unsigned.apk'
        $task = @("-PlosuteVersion=$ReleaseVersion", ':app:assembleRelease')
        $result = 'bin/Losute-Android-arm64-unsigned.apk'
    } else {
        $apk = 'android/app/build/outputs/apk/debug/app-debug.apk'
        $task = @(':app:assembleDebug')
        $result = 'bin/Losute-Android-arm64.apk'
    }
    # A fresh archive avoids keeping unused space from a previous native library.
    if (Test-Path -LiteralPath $apk -PathType Leaf) { Remove-Item -LiteralPath $apk }
    & $Gradle -p android --console=plain @network @task
    & "$tools\zipalign.exe" -c -P 16 4 $apk
    if (!$ReleaseVersion) { & "$tools\apksigner.bat" verify --verbose $apk }
    $zip = [IO.Compression.ZipFile]::OpenRead((Resolve-Path $apk).Path)
    try {
        foreach ($entry in "lib/$target/liblosute.so",'assets/THIRD-PARTY-NOTICES.txt') {
            if (!$zip.GetEntry($entry).Length) { throw "Missing $entry in APK" }
        }
    } finally { $zip.Dispose() }
    Copy-Item -LiteralPath $apk -Destination $result -Force
    Get-FileHash -LiteralPath $result -Algorithm SHA256
    if ($UsbTest -or $Install) {
        if ((& $Adb -d get-state) -ne 'device') { throw 'Connect one authorized phone via USB.' }
        $abis = (& $Adb -d shell getprop ro.product.cpu.abilist).Trim().Split(',')
        if ($target -notin $abis) { throw 'An ARM64 phone is required.' }
    }
    if ($UsbTest) {
        # Follow the Android build's package list as the network modules evolve.
        # Run direct last because its USB peer is built for Windows.
        $modules = go list -tags usbtest -f '{{if or .TestGoFiles .XTestGoFiles}}{{.Dir}}{{end}}' ./internal/network/... ./internal/direct/...
        foreach ($dir in $modules) {
            $package = [IO.Path]::GetRelativePath("$PSScriptRoot/internal", $dir).Replace('\', '/')
            if ($package -ne 'direct') { Test-LosuteUsb $package '^Test.*$' }
        }
        Test-LosuteUsb 'traversal' '^Test.*$'
        Test-LosuteUsb 'tcpopen' '^Test.*$'
        Test-LosuteUsb 'vnet' '^(Test.*|FuzzRoomPacket)$'
        Test-LosuteUsb 'app' '^(TestAllServicesOnVirtualIP|TestMobilePortAction|TestMobileNetworkLifecycle|TestInvitationFailureKeepsNetwork)$'
        $directTests = @(
            'TCP.*', 'Network.*', 'PairedUDP.*', 'Punched.*', 'SilentUDP4.*', 'MTU.*', 'LoopbackNetwork', 'LoopbackMultipleMembers',
            'MessageDirection', 'MessageHistory', 'VNetOverICE', 'GenericIPNetwork',
            'WriterHandoff.*', 'Handoff.*', 'FirstPacketAfterIdle.*', 'LateHeartbeat.*', 'Live.*PayloadBlackhole',
            'LANPort.*', 'ReceiveReady', 'DeviceFairness', 'DeviceQueueBoundAndLease', 'DeviceWriterBackpressure', 'PacedBurstUsesFeedbackWindow',
            'FirstPongResumesIdleWriter', 'RepeatedProfileStillAcceptsChanges', 'RosterPreservesNewLettersOnly'
        )
        Test-LosuteUsb 'direct' ('^Test(' + ($directTests -join '|') + ')$')
    }
    if ($Install) {
        & $Adb -d install -r $result
        & $Adb -d shell am start -W -n app.losute/.MainActivity
    }
} finally {
    foreach ($name in $previous.Keys) { [Environment]::SetEnvironmentVariable($name, $previous[$name]) }
    Pop-Location
}
