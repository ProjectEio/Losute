import { MessageCircle } from 'lucide-react'
import type { Peer } from '@/core/model/network'
import type { Room } from '@/core/model/room'
import { Avatar } from '@/features/profile/Avatar'
import { connectionLabel, reachable } from '@/features/members/peers'
import { Inspector } from '@/features/diagnostics/Inspector'
import { PortSharing } from './PortSharing'
import { Title } from '../ui/Title'
import { CopyButton } from '../ui/CopyButton'

export function PeerDetails({
  peer,
  room,
  back,
  send,
}: {
  peer: Peer
  room: Room
  back: () => void
  send: () => void
}) {
  return (
    <section className="mDetail">
      <Title title="成员详情" back={back} />
      <div className="mScroll">
        <div className="mPanel mPeerCard">
          <Avatar peer={peer} />
          <div>
            <b>{peer.Name}</b>
            <CopyButton value={peer.IP} label="复制成员 IP">
              <code>{peer.IP}</code>
            </CopyButton>
          </div>
          <button onClick={send} aria-label="发消息">
            <MessageCircle />
            消息
          </button>
        </div>
        {room.Access === 'mapping' && <PortSharing key={peer.ID} room={room} peer={peer} />}
        <div className="mSectionTitle">
          <h2>连接路径</h2>
          <span className={reachable(peer) ? 'good' : ''}>{connectionLabel(peer)}</span>
        </div>
        <Inspector room={room} peer={peer} />
      </div>
    </section>
  )
}
