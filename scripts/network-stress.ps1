#requires -Version 7.3
[CmdletBinding()]
param(
    [ValidateRange(2, 50)]
    [int]$Members = 50,
    [switch]$Flow,
    [switch]$Deep,
    [switch]$Bench
)

$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
$previousSize = $env:LOSUTE_CHAOS_SIZE
$previousDeep = $env:LOSUTE_DEEP
$previousFlow = $env:LOSUTE_FLOW
$packages = @(
    './internal/direct', './internal/direct/heartbeat', './internal/network/stunpool',
    './pkg/netsim', './pkg/route', './internal/vnet'
)

Push-Location -LiteralPath (Join-Path $PSScriptRoot '..')
try {
    # Keep the live sessions separate from CPU-intensive simulations and benchmarks.
    $env:LOSUTE_CHAOS_SIZE = $Members
    go test -count=1 -v -timeout=7m -run '^TestGrowingRoomMixedNAT$' ./internal/direct

    $checks = @(
        'MixedNATRooms', 'ChangingDelayAndOutage', 'ExtremeFaultMatrix', 'ChaosReplayAndRecovery',
        'FirstPongResumesIdleWriter', 'StableMappingOrderAcrossRTTChanges', 'SinglePacketMatchesDraft',
        'RepeatedProfileStillAcceptsChanges', 'RosterPreservesNewLettersOnly', 'ResumeOnSlowerPath',
        'ChangingPathRanking', 'MeshRankingMatchesExhaustive', 'ConcurrentRoomSelection',
        'LearnedServiceRate', 'SplitDatagramPacing', 'DeviceFairness', 'DeviceQueueBoundAndLease',
        'DeviceWriterBackpressure', 'TCPStreamCoalescedReads', 'ChecksumLengths'
    )
    go test -count=1 -v -run ('^Test(' + ($checks -join '|') + ')$') @packages

    if ($Flow) {
        $env:LOSUTE_FLOW = '1'
        go test -count=1 -v -run '^TestCapacitySweep
        $env:LOSUTE_DEEP = '1'
        go test -count=1 -v -run '^TestDeep(Topology|MixedProfiles|RecoverySoak)$' ./pkg/netsim
    }
    if ($Bench) {
        $benchmarks = @(
            'UnicastTick', 'RoomRefresh', 'MeshRouting', 'RoomSelection', 'ChangingSelector',
            'ReceiverLossFeedback', 'HeartbeatFeedback', 'WorldOutage', 'Checksum'
        )
        go test -run '^$' -bench ('^Benchmark(' + ($benchmarks -join '|') + ')$') -benchmem -count=3 -benchtime=150ms -p=1 -cpu=1 @packages
    }
} finally {
    $env:LOSUTE_CHAOS_SIZE = $previousSize
    $env:LOSUTE_DEEP = $previousDeep
    $env:LOSUTE_FLOW = $previousFlow
    Pop-Location
}
 ./pkg/netsim
        go test -count=1 -v -run '^TestSaturatedLoopback
        $env:LOSUTE_DEEP = '1'
        go test -count=1 -v -run '^TestDeep(Topology|MixedProfiles|RecoverySoak)$' ./pkg/netsim
    }
    if ($Bench) {
        $benchmarks = @(
            'UnicastTick', 'RoomRefresh', 'MeshRouting', 'RoomSelection', 'ChangingSelector',
            'ReceiverLossFeedback', 'HeartbeatFeedback', 'WorldOutage'
        )
        go test -run '^$' -bench ('^Benchmark(' + ($benchmarks -join '|') + ')$') -benchmem -count=3 -benchtime=150ms -p=1 -cpu=1 @packages
    }
} finally {
    $env:LOSUTE_CHAOS_SIZE = $previousSize
    $env:LOSUTE_DEEP = $previousDeep
    Pop-Location
}
 ./internal/direct
    }
    if ($Deep) {
        $env:LOSUTE_DEEP = '1'
        go test -count=1 -v -run '^TestDeep(Topology|MixedProfiles|RecoverySoak)$' ./pkg/netsim
    }
    if ($Bench) {
        $benchmarks = @(
            'UnicastTick', 'RoomRefresh', 'MeshRouting', 'RoomSelection', 'ChangingSelector',
            'ReceiverLossFeedback', 'HeartbeatFeedback', 'WorldOutage'
        )
        go test -run '^$' -bench ('^Benchmark(' + ($benchmarks -join '|') + ')$') -benchmem -count=3 -benchtime=150ms -p=1 -cpu=1 @packages
    }
} finally {
    $env:LOSUTE_CHAOS_SIZE = $previousSize
    $env:LOSUTE_DEEP = $previousDeep
    Pop-Location
}
