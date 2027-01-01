import { ChannelExpiry } from '@/features/invitations/ChannelExpiry'
import { useState } from 'react'
import { Share2 } from 'lucide-react'
import type { Room } from '@/core/model/room'
import { inviteStatus } from '@/features/invitations/invitation'
import { useInvitation } from '@/features/invitations/useInvitation'
import { Confirm, Dialog } from '@/shared/ui/Dialog'
import { StatusLine } from '@/shared/ui/StatusLine'
import { shareInvite } from '../native/channel'
import { Busy } from '../ui/Title'
import { CopyButton } from '../ui/CopyButton'

export function InvitationSheet({
  room,
  settings,
  close,
}: {
  room: Room
  settings: boolean
  close: () => void
}) {
  const { busy, error, report, confirm, stop, disabled, opening, label } = useInvitation(room, close)
  const [confirmStop, ask] = useState(false)
  return (
    <Dialog title={settings ? '网络设置' : '邀请成员'} close={close}>
      {settings && (
        <dl className="mNetInfo">
          <div>
            <dt>当前模式</dt>
            <dd>{room.Access === 'mapping' ? '反向代理' : '网络隧道'}</dd>
          </div>
          <div>
            <dt>网段</dt>
            <dd>{room.LAN.Subnet}</dd>
          </div>
        </dl>
      )}
      {room.Code && <ReadyInvitation room={room} report={report} />}
      <ChannelExpiry room={room} />
      {room.Code && (
        <button className="mStopInvite" disabled={busy} onClick={() => ask(true)}>
          关闭邀请通道
        </button>
      )}
      <StatusLine message={error || room.InviteError} />
      <footer>
        <button disabled={disabled} className="primary" onClick={confirm}>
          {opening && <Busy />}
          {label}
        </button>
      </footer>
      {confirmStop && (
        <Confirm title="关闭邀请通道？" label="关闭通道" close={() => ask(false)} accept={stop} />
      )}
    </Dialog>
  )
}

function ReadyInvitation({ room, report }: { room: Room; report: (message: string) => void }) {
  async function share() {
    try {
      await shareInvite(room.Code)
    } catch (e) {
      if (e instanceof DOMException && e.name === 'AbortError') return
      report('无法打开分享面板，请复制邀请码')
    }
  }
  return (
    <div className="mInviteReady">
      <span>{inviteStatus(room) || '当前邀请码'}</span>
      <div>
        <CopyButton label="复制邀请码" value={room.Code} sensitive />
        <button onClick={() => void share()}>
          <Share2 />
          分享
        </button>
      </div>
    </div>
  )
}
