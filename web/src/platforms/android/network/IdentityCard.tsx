import { ArrowRightLeft, LogOut, Pencil, ShieldCheck, UserPlus } from 'lucide-react'
import { useControls } from '@/core/dashboard/controls'
import type { Room } from '@/core/model/room'
import { inviteStatus } from '@/features/invitations/invitation'
import { Avatar } from '@/features/profile/Avatar'
import { Busy } from '../ui/Title'
import { CopyButton } from '../ui/CopyButton'

export function IdentityCard({ room, invite, leave }: { room: Room; invite: () => void; leave: () => void }) {
  const { editProfile, busy } = useControls()
  const mapping = room.Access === 'mapping'
  const opening = room.PublicSignal === 'opening'
  return (
    <div className="mPanel mIdentity">
      <div className="mMyName">
        <button onClick={editProfile} aria-label="编辑个人资料">
          <Avatar name={room.Name} />
          <b>{room.Name}</b>
          <Pencil />
        </button>
        <span className="mAccessLabel">
          {mapping ? <ArrowRightLeft /> : <ShieldCheck />}
          {mapping ? '反向代理' : '网络隧道'}
        </span>
      </div>
      <div className="mAddress">
        <CopyButton value={room.LAN.IP} label="复制本机 IP">
          <code>{room.LAN.IP}</code>
        </CopyButton>
        <span>本机 IP</span>
      </div>
      <div className="mNetworkActions">
        {room.Code && !opening ? (
          <CopyButton className="primary" label="复制邀请码" sensitive value={room.Code} />
        ) : (
          <button className="primary" onClick={invite} disabled={busy || opening}>
            {opening ? (
              <>
                <Busy />
                申请中…
              </>
            ) : (
              <>
                <UserPlus />
                邀请成员
              </>
            )}
          </button>
        )}
        <button onClick={leave} disabled={busy}>
          <LogOut />
          离开网络
        </button>
      </div>
      {room.PublicSignal && room.PublicSignal !== 'ready' && room.PublicSignal !== 'opening' && (
        <p className="mSignal" role="status">
          {inviteStatus(room)}
        </p>
      )}
    </div>
  )
}
