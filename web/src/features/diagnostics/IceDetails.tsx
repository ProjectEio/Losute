import type { Peer } from '@/core/model/network'
import { iceLabels, mappingLabels, natModeText, pathName, strategyLabels, types } from './format'

type Status = Peer['ICE'][number]

function connectionState(peer: Peer, status: Status) {
  if (status.State === 'connected' && !peer.Paths.some((path) => path.Name === status.Network && path.Up)) {
    return '心跳中断'
  }
  return iceLabels[status.State] || status.State
}

function punchSummary(x: Status) {
  if (!x.LocalMode && !x.RemoteMode && !x.Strategy) return null
  const modes =
    x.LocalMode || x.RemoteMode ? `${natModeText(x.LocalMode)} ↔ ${natModeText(x.RemoteMode)}` : ''
  const strat = x.Strategy ? strategyLabels[x.Strategy] || x.Strategy : ''
  return (
    <>
      <br />
      {[modes, strat].filter(Boolean).join(' · ')}
    </>
  )
}

function tcpMappingNote(x: Status) {
  if (!x.TCPMapping) return null
  const label =
    x.TCPMapping === 'variable-port'
      ? '本机 TCP 公网端口随目标变化'
      : '本机 TCP 映射 · ' + (mappingLabels[x.TCPMapping] || x.TCPMapping)
  return (
    <>
      <br />
      {label}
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
        {punchSummary(x)}
      </>
    )
  }
  const tcp = tcpMappingNote(x)
  const punch = punchSummary(x)
  if (!tcp && !punch) return null
  return (
    <>
      {tcp}
      {punch}
    </>
  )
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
