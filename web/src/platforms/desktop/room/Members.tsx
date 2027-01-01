import { useState } from 'react'
import { Search } from 'lucide-react'
import type { Room } from '@/core/model/room'
import { Inspector } from '@/features/diagnostics/Inspector'
import { rttText } from '@/features/diagnostics/format'
import { connectionLabel, matching, reachable, rtt } from '@/features/members/peers'
import { Avatar } from '@/features/profile/Avatar'
import { Mascot } from '@/shared/ui/Mascot'
import { useMemberNavigation } from './useMemberNavigation'

export function Members({ room: r }: { room: Room }) {
  const [filter, search] = useState('')
  const [selected, select] = useState('')
  const peers = matching(r.Peers, filter)
  const peer = peers.find((p) => p.ID === selected) || peers[0]
  const { list, navigate } = useMemberNavigation(peers, peer?.ID, filter, select)
  if (!r.Peers.length)
    return (
      <div className="empty waiting">
        <Mascot />
        等待成员加入
      </div>
    )
  return (
    <div className="workspace">
      <div className="directory">
        <label className="search">
          <Search />
          <input
            type="search"
            aria-label="查找成员"
            placeholder="搜索昵称、IP 或 MAC"
            value={filter}
            onChange={(e) => search(e.target.value)}
          />
        </label>
        <div ref={list} className="peersList">
          {peers.map((p, index) => (
            <button
              key={p.ID}
              onClick={() => select(p.ID)}
              onKeyDown={(e) => navigate(e, index)}
              className="peerRow"
              aria-pressed={p.ID === peer?.ID}
            >
              <span className="portrait">
                <Avatar peer={p} />
                <i className={reachable(p) ? (p.ViaID ? 'via' : 'up') : ''} />
              </span>
              <b>{p.Name}</b>
              <span>{reachable(p) ? rttText(rtt(p)) : '—'}</span>
              <code>{p.IP || '—'}</code>
              <span className="muted">{connectionLabel(p)}</span>
            </button>
          ))}
        </div>
        {!peer && <div className="empty">未找到成员</div>}
      </div>
      {peer && <Inspector key={peer.ID} peer={peer} room={r} />}
    </div>
  )
}
