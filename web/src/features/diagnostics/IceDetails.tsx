import type { Peer, PunchStatus } from '@/core/model/network'
import { iceLabels, natModeText, pathName, strategyLabels, types } from './format'

type Status = Peer['ICE'][number]

function connectionState(peer: Peer, status: Status) {
  if (status.State === 'connected' && !peer.Paths.some((path) => path.Name === status.Network && path.Up)) {
    return '心跳中断'
  }
  return iceLabels[status.State] || status.State
}

function punchSummary(p?: PunchStatus) {
  if (!p) return null
  const modes = p.Local?.Mode || p.Remote?.Mode ? `${natModeText(p.Local)} ↔ ${natModeText(p.Remote)}` : ''
  const strat = p.Strategy ? strategyLabels[p.Strategy] || p.Strategy : ''
  const text = [modes, strat].filter(Boolean).join(' · ')
  if (!text) return null
  return (
    <>
      <br />
      {text}
    </>
  )
}

function transportDetails(x: Status) {
  if (x.State === 'connected') {
    return (
      <>
        <br />
        {types[x.LocalType] || x.LocalType} → {types[x.RemoteType] || x.RemoteType}
        {'　建连'} {x.SetupMS} ms
        {'　数据帧 发 / 收 '} {x.SentFrames} / {x.ReceivedFrames}
        {x.PathMTU && '　已验证路径 MTU ' + x.PathMTU + ' B'}
        {x.ShardBytes && '　单片载荷 ' + x.ShardBytes + ' B'}
        {punchSummary(x.Punch)}
      </>
    )
  }
  return punchSummary(x.Punch)
}

export function IceDetails({ peer: p }: { peer: Peer }) {
  return (
    <details className="ice">
      <summary>ICE 连接详情</summary>
      {p.ICE.map((x) => (
        <div key={x.Network}>
          <b>{pathName(x.Network)}</b>
          <span>{connectionState(p, x)}</span>
          {x.Generation > 0 && (
            <small>
              第 {x.Generation} 轮{x.Migrations ? ` · 迁移 ${x.Migrations} 次` : ''}
              {'　地址数 本机'} {x.Local}
              {!x.Complete && '（收集中）'} / 对端 {x.Remote}
              {x.Gateway && '　网关 ' + x.Gateway}
              {transportDetails(x)}
            </small>
          )}
        </div>
      ))}
    </details>
  )
}
