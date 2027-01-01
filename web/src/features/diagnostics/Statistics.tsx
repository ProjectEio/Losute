import type { Room } from '@/core/model/room'
import { capabilityRows } from './localNetwork'
import { Observations } from './Observations'
import { Rows } from './Rows'

export function Statistics({ room: r, headings }: { room: Room; headings?: boolean }) {
  const l = r.LAN
  const addresses: [string, string | number][] = [
    ['本机 IP', l.IP || '—'],
    ['MAC', l.MAC || '—'],
    ['网段', l.Subnet || '—'],
    ['广播地址', l.Broadcast || '—'],
  ]
  if (l.Adapter) addresses.push(['网卡', l.Adapter], ['丢弃', l.AdapterDrops])
  if (r.Access === 'mapping') addresses.push(['转发连接', r.ActiveServices])
  addresses.push(...capabilityRows(r.Network))
  return (
    <div className="statsSplit">
      {headings && <h2>本机网络</h2>}
      <Rows rows={addresses} />
      {headings && <h2>交换统计</h2>}
      <Rows
        rows={[
          ['单播发送 / 未知目标', l.Unicast + ' / ' + l.Unknown],
          ['广播发送 / 接收', l.Broadcasts + ' / ' + l.Received],
          ['广播抑制', l.Suppressed],
          ['首跳副本 / 节省', l.Copies + ' / ' + l.Saved],
          ['代发广播', l.Fanout],
          ['中转入队 / 拒收', r.Forwarded + ' / ' + r.ForwardDrops],
          ['转发估算', (r.ForwardBytes / 1024).toFixed(1) + ' KiB'],
          ['无变更 / 成员同步', l.Unchanged + ' / ' + l.Polls],
          ['定向 ICE 更新', l.Letters],
        ]}
      />
      <Observations room={r} />
    </div>
  )
}
