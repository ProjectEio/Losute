import type { Room } from '@/core/model/room'
import { Statistics } from '@/features/diagnostics/Statistics'
import { networkWarning } from '@/features/members/peers'
import { StatusLine } from '@/shared/ui/StatusLine'
import { Title } from '../ui/Title'

export function NetworkStats({ room }: { room: Room }) {
  return (
    <section className="mScroll mStatistics">
      <Title title="网络统计" />
      <StatusLine message={networkWarning(room)} />
      <div className="mPanel mNumbers">
        <div>
          <b>{1 + room.Peers.length}</b>
          <small>网络成员</small>
        </div>
        <div>
          <b>{room.LAN.Unicast}</b>
          <small>单播发送</small>
        </div>
        <div>
          <b>{room.Forwarded}</b>
          <small>中转入队</small>
        </div>
      </div>
      <Statistics room={room} headings />
    </section>
  )
}
