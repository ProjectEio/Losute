import type { Peer } from '@/core/model/network'
import { iceLabels, mappingLabels, pathName, types } from './format'

export function IceDetails({ peer: p }: { peer: Peer }) {
  return (
    <details className="ice">
      <summary>ICE 连接详情</summary>
      {p.ICE.map((x) => (
        <div key={x.Network}>
          <b>{pathName(x.Network)}</b>
          <span>
            {x.State === 'connected' && !p.Paths.some((v) => v.Name === x.Network && v.Up)
              ? '心跳中断'
              : iceLabels[x.State] || x.State}
          </span>
          {x.Generation > 0 && (
            <small>
              第 {x.Generation} 轮{x.Migrations ? ` · 迁移 ${x.Migrations} 次` : ''}
              {'　候选 本机'} {x.Local}
              {!x.Complete && '（收集中）'} / 对端 {x.Remote}
              {x.Gateway && '　网关 ' + x.Gateway}
              {x.TCPMapping && x.State !== 'connected' && (
                <>
                  <br />
                  {x.TCPMapping === 'variable-port'
                    ? '本机 TCP 公网端口随目标变化'
                    : '本机 TCP 映射 · ' + (mappingLabels[x.TCPMapping] || x.TCPMapping)}
                </>
              )}
              {x.State === 'connected' && (
                <>
                  <br />
                  {types[x.LocalType] || x.LocalType} → {types[x.RemoteType] || x.RemoteType}
                  {'　建连'} {x.SetupMS} ms
                </>
              )}
            </small>
          )}
        </div>
      ))}
    </details>
  )
}
