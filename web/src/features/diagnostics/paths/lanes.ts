import type { Hop, Path, Peer } from '@/core/model/network'
import type { Room } from '@/core/model/room'
import { pathName } from '../format'

export type Step = Hop & { member: Peer }
export type Lane = {
  id: string
  title: string
  delay?: number
  kind: 'main' | 'second' | 'active' | 'via' | 'idle' | 'off'
  path?: Path
  hops?: [Step, ...Step[]]
}

function nonempty<T>(items: T[]): items is [T, ...T[]] {
  return items.length > 0
}

function pathRole(peer: Peer, path: Path): Lane['kind'] {
  if (path.Stalled || !path.Up) return 'off'
  if (peer.ViaID) return 'idle'
  if (peer.Plan.Primary === path.Name) return 'main'
  if (peer.Plan.Secondary === path.Name) return 'second'
  if (path.Delivery > 0) return 'active'
  return 'idle'
}

export function lanes(p: Peer, room: Room): [Lane, ...Lane[]] {
  const result: Lane[] = []
  let members: Map<string, Peer> | undefined
  function relay(links: Hop[], delay: number, kind: 'via' | 'idle') {
    if (!links.length) return
    members ??= new Map(room.Peers.map((x) => [x.ID, x]))
    const hops: Step[] = []
    for (const link of links) {
      const member = members.get(link.ID)
      if (!member) return
      hops.push({ ...link, member })
    }
    if (!nonempty(hops)) return
    const title = hops.length === 2 ? hops[0].member.Name : hops.length + ' 跳'
    result.push({ id: hops.map((h) => h.ID).join('/'), title, delay, kind, hops })
  }
  relay(p.Hops, p.ViaRTT, 'via')
  for (const path of p.Paths) {
    const id = path.Name
    if (
      !path.Up &&
      !path.Stalled &&
      !p.ICE.some(
        (v) => v.Network === id && ['connected', 'restart', 'timeout', 'exhausted'].includes(v.State),
      )
    )
      continue
    const kind = pathRole(p, path)
    result.push({ id, path, kind, title: pathName(id), delay: kind === 'off' ? undefined : path.RTT })
  }
  relay(p.Backup, p.BackupRTT, 'idle')
  if (nonempty(result)) return result
  return [{ id: 'offline', title: p.OnDemand ? '按需直连' : '正在连接', kind: 'off' }]
}

export const labels = {
  main: '主路径',
  second: '辅路',
  active: '并行',
  idle: '备用',
  off: '暂停',
  via: '中转',
}
