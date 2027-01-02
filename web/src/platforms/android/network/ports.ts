import type { PortProtocol, PortShare } from '@/core/model/room'

export const protocols: Record<PortProtocol, string> = { both: 'TCP + UDP', tcp: 'TCP', udp: 'UDP' }

function port(value: string) {
  const n = Number(value)
  return Number.isInteger(n) && n > 0 && n <= 65535 && String(n) === value ? n : 0
}

export function portMapping(peerID: string, target: string, local: string, protocol: PortProtocol) {
  const targetPort = port(target)
  const listenPort = port(local || target)
  const invalid = Boolean((target && !targetPort) || (local && !listenPort))
  const share: PortShare | undefined =
    targetPort && listenPort
      ? {
          PeerID: peerID,
          TargetPort: targetPort,
          ListenPort: listenPort,
          Protocol: protocol,
        }
      : undefined
  return { invalid, share }
}
