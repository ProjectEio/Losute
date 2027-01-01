import type { Peer } from '@/core/model/network'
import { ms } from '../format'
import { labels, type Lane } from './lanes'
import { Chart } from './Chart'

export function PathMetrics({ peer, selected, points }: { peer: Peer; selected: Lane; points: number[] }) {
  const { path } = selected
  return (
    <>
      {' '}
      {path && selected.delay !== undefined ? (
        <div className="pathFacts">
          <span className={selected.kind}>
            {labels[selected.kind]} · {path.Name.toUpperCase()}
          </span>
          <span>
            抖动 <b>{ms(path.Jitter)} ms</b>
          </span>
          <span>
            丢包 <b>{(100 * path.Loss).toFixed(1)}%</b>
          </span>
          <span>
            排队 <b>{ms(path.Queue)} ms</b>
          </span>
        </div>
      ) : selected.hops ? (
        <div className="pathFacts relayFacts">
          <span className={selected.kind}>
            {selected.kind === 'via' ? '中转' : '备选'} · {selected.hops.length} 跳
          </span>
          <span>
            发送 <b>{peer.RelayedSent}</b>
          </span>
          <span>
            接收 <b>{peer.RelayedReceived}</b>
          </span>
        </div>
      ) : null}
      <Latency selected={selected} points={points} />
    </>
  )
}

function Latency({ selected, points }: { selected: Lane; points: number[] }) {
  if (selected.delay === undefined) return null
  return (
    <div className="peerLatency">
      <span>
        {selected.hops ? '估算 RTT' : 'RTT'} <strong>{selected.delay ? ms(selected.delay) : '测量中'}</strong>
        {selected.delay ? ' ms' : ''}
      </span>
      {points.length > 1 && (
        <Chart
          values={points}
          color={selected.kind === 'via' ? '#da9026' : selected.kind === 'second' ? '#ed7ea1' : '#4b9fe9'}
        />
      )}
    </div>
  )
}
