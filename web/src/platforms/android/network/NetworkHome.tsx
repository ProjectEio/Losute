import { useState } from 'react'
import { RefreshCw, SlidersHorizontal } from 'lucide-react'
import { useControls } from '@/core/dashboard/controls'
import type { Room } from '@/core/model/room'
import { matching, memberCounts, networkWarning } from '@/features/members/peers'
import { Mascot } from '@/shared/ui/Mascot'
import { Confirm } from '@/shared/ui/Dialog'
import { StatusLine } from '@/shared/ui/StatusLine'
import { useAndroidBack } from '../native/useAndroidBack'
import { Title } from '../ui/Title'
import { InvitationSheet } from '../invitations/InvitationSheet'
import { MemberRow, MemberSearch } from '../members/Members'
import { IdentityCard } from './IdentityCard'

export function NetworkHome({
  room,
  inspect,
  visible,
}: {
  room: Room
  inspect: (id: string) => void
  visible: boolean
}) {
  const { busy, actions } = useControls()
  const [dialog, show] = useState<'invite' | 'settings' | 'leave' | null>(null)
  const [query, search] = useState('')
  const peers = room.Peers
  const members = matching(peers, query)
  const { total, active } = memberCounts(room)
  useAndroidBack(visible && !!query, () => search(''), 3)
  return (
    <>
      <Title title="我的网络">
        <RefreshButton />
        <button aria-label="网络设置" className="icon" onClick={() => show('settings')}>
          <SlidersHorizontal />
        </button>
      </Title>
      <IdentityCard room={room} invite={() => show('invite')} leave={() => show('leave')} />
      {room.Shares?.map((rule) => (
        <button className="mSharedLink" key={rule.ListenPort} onClick={() => inspect(rule.PeerID)}>
          <span>局域网 · {rule.ListenPort}</span>
          <b>
            {peers.find((p) => p.ID === rule.PeerID)?.Name} · {rule.TargetPort}
          </b>
        </button>
      ))}
      <StatusLine message={networkWarning(room)} />
      {room.InviteError && (
        <div className="warning" role="alert">
          {room.InviteError}
          <button className="bare" disabled={busy} onClick={() => show('invite')}>
            重新邀请
          </button>
        </div>
      )}
      <div className="mSectionTitle">
        <h2>
          网络成员 <span>{total}</span>
        </h2>
        {peers.length > 0 && (
          <small>
            可达 {active} / {peers.length}
          </small>
        )}
      </div>
      {peers.length ? (
        <>
          <MemberSearch query={query} update={search} />
          <div className="mPeerList">
            {members.map((p) => (
              <MemberRow key={p.ID} peer={p} choose={() => inspect(p.ID)} />
            ))}
            {!members.length && <p className="mPlaceholder">没有匹配的成员</p>}
          </div>
        </>
      ) : (
        <div className="mWaiting">
          <Mascot />
          <b>等待成员加入</b>
        </div>
      )}
      {(dialog === 'invite' || dialog === 'settings') && (
        <InvitationSheet room={room} settings={dialog === 'settings'} close={() => show(null)} />
      )}
      {dialog === 'leave' && (
        <Confirm title="离开网络？" label="离开网络" close={() => show(null)} accept={actions.leave} />
      )}
    </>
  )
}

function RefreshButton() {
  const { busy, actions } = useControls()
  const [reconnecting, setReconnecting] = useState(false)
  const disabled = busy || reconnecting
  async function refreshLinks() {
    if (disabled) return
    setReconnecting(true)
    try {
      await actions.reconnect()
    } finally {
      setReconnecting(false)
    }
  }
  return (
    <button aria-label="刷新连接" className="icon" disabled={disabled} onClick={() => void refreshLinks()}>
      <RefreshCw className={reconnecting ? 'mBusy' : ''} />
    </button>
  )
}
