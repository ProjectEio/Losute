import type { Peer } from '@/core/model/network'
import { fec, ms, pathName, rttText } from './format'
import { Rows } from './Rows'

export function TransportDetails({ peer: p }: { peer: Peer }) {
  const upPaths = p.Paths.filter((x) => x.Up)
  return (
    <details className="ice">
      <summary>传输统计</summary>
      <code className="mac">{p.MAC || p.ID}</code>
      <section className="transportTable">
        <div>
          <span>路径</span>
          <span>RTT</span>
          <span>抖动</span>
          <span>丢包</span>
          <span>排队</span>
        </div>
        {upPaths.map((x) => (
          <div
            className={x.Stalled ? 'blocked' : x.Name === p.Plan.Primary && !p.ViaID ? 'selected' : ''}
            key={x.Name}
          >
            <b>
              {x.Name.toUpperCase()}
              {x.Stalled ? ' · 暂停' : ''}
            </b>
            <span>{rttText(x.RTT)}</span>
            <span>{ms(x.Jitter)} ms</span>
            <span>{(x.Loss * 100).toFixed(1)}%</span>
            <span>{ms(x.Queue)} ms</span>
          </div>
        ))}
      </section>
      <Rows
        rows={[
          ['发送 / 接收 / 丢弃', p.Sent + ' / ' + p.Received + ' / ' + p.Dropped],
          ['FEC / 重建', (p.ViaID ? '逐跳' : fec(p.Plan)) + ' / ' + p.Recovered],
          ['切换次数', p.Switches],
        ]}
      />
      <Rows rows={[['中转发送 / 接收', p.RelayedSent + ' / ' + p.RelayedReceived]]} />
      {upPaths.map((x) => (
        <div key={x.Name}>
          <b>{pathName(x.Name)}</b>
          <small>
            估速 {(x.Rate / 125).toFixed(1)} kbps · 反馈 {(x.Delivery / 125).toFixed(1)} kbps · 乱序{' '}
            {x.Reordered}
          </small>
        </div>
      ))}
    </details>
  )
}
