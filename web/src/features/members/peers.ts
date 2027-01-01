import type { Peer } from '@/core/model/network'
import type { Room } from '@/core/model/room'

export const reachable = (p: Peer) => !!(p.Plan.Primary || p.ViaID)
export const rtt = (p: Peer) => (p.ViaID ? p.ViaRTT : p.Paths.find((x) => x.Name === p.Plan.Primary)?.RTT)

export function connectionLabel(p: Peer) {
  if (p.ViaID) return p.Hops.length > 2 ? '多跳' : '中转'
  if (p.Plan.Secondary) return '多路径'
  if (p.Plan.Primary) return '直连'
  return p.OnDemand ? '按需' : '连接中'
}

export function matching(peers: Peer[], query: string) {
  const q = query.toLowerCase().trim()
  return q ? peers.filter((p) => [p.Name, p.IP, p.MAC].some((t) => t.toLowerCase().includes(q))) : peers
}

export function memberCounts(room: Room) {
  const peers = room.Peers
  return { total: peers.length + 1, remote: peers.length, active: peers.filter(reachable).length }
}

export function congestionWarning(room: Room) {
  if (room.UplinkGuard) return '上行拥塞，已减少冗余传输'
  if (room.Peers.some((p) => p.Plan.Cautious)) return '延迟上升，已减少冗余传输'
  return ''
}

export function networkWarning(room: Room) {
  return room.LAN.AdapterError || room.Warning || congestionWarning(room)
}
