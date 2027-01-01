import { useState } from 'react'
import { Share2 } from 'lucide-react'
import type { Room } from '@/core/model/room'
import { invitationLabel, inviteStatus } from '@/features/invitations/providers'
import { useInvitation } from '@/features/invitations/useInvitation'
import { Confirm, Dialog } from '@/shared/ui/Dialog'
import { StatusLine } from '@/shared/ui/StatusLine'
import { shareInvite } from '../native/channel'
import { Login } from '../settings/Login'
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
  const invitation = useInvitation(room, close)
  const { busy, needsCode, needsLogin, error, report, submit } = invitation
  const [confirm, ask] = useState(false)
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
      {needsCode && needsLogin && <Login />}
      {room.Code && (
        <button className="mStopInvite" disabled={busy} onClick={() => ask(true)}>
          关闭邀请通道
        </button>
      )}
      <StatusLine message={error || room.InviteError} />
      <InvitationAction room={room} invitation={invitation} close={close} />
      {confirm && (
        <Confirm
          title="关闭邀请通道？"
          label="关闭通道"
          close={() => ask(false)}
          accept={() => submit('close')}
        />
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

function InvitationAction({
  room,
  invitation,
  close,
}: {
  room: Room
  invitation: ReturnType<typeof useInvitation>
  close: () => void
}) {
  const { busy, opening, waiting, needsCode, needsLogin, submit } = invitation
  const login = needsCode && needsLogin
  return (
    <footer>
      <button
        disabled={busy || login || opening}
        className="primary"
        onClick={() => (needsCode ? void submit('invite') : close())}
      >
        {waiting || opening ? (
          <>
            <Busy />
            正在申请入口…
          </>
        ) : (
          invitationLabel(room, needsCode)
        )}
      </button>
    </footer>
  )
}
