import { useState } from 'react'
import type { Room } from '@/core/model/room'
import { Statistics } from '@/features/diagnostics/Statistics'
import { memberCounts, congestionWarning } from '@/features/members/peers'
import { Members } from './Members'
import { Messages } from './Messages'

type Tab = 'members' | 'stats' | 'chat'
export function RoomMonitor({ room: r }: { room: Room }) {
  const [view, change] = useState<Tab>('members')
  const { total, active, remote } = memberCounts(r)
  const warning = r.LAN.AdapterError || congestionWarning(r)
  return (
    <>
      {warning && <div className="warning">{warning}</div>}
      <div className="subnav">
        <button aria-pressed={view === 'members'} onClick={() => change('members')}>
          成员 <small>{total}</small>
        </button>
        <button aria-pressed={view === 'stats'} onClick={() => change('stats')}>
          交换统计
        </button>
        <button aria-pressed={view === 'chat'} onClick={() => change('chat')}>
          消息 <small>{r.Messages.length || ''}</small>
        </button>
        {remote > 0 && (
          <small>
            可达 {active}/{remote}
          </small>
        )}
      </div>
      {view === 'members' ? (
        <Members room={r} />
      ) : view === 'stats' ? (
        <Statistics room={r} />
      ) : (
        <Messages room={r} />
      )}
    </>
  )
}
