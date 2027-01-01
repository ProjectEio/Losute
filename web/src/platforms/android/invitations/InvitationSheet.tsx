import { useState } from 'react'
import { Share2 } from 'lucide-react'
import type { Room } from '@/core/model/room'
import { inviteStatus } from '@/features/invitations/providers'
import { useInvitation } from '@/features/invitations/useInvitation'
import { Confirm, Dialog } from '@/shared/ui/Dialog'
import { StatusLine } from '@/shared/ui/StatusLine'
import { shareInvite } from '../native/channel'
import { Login } from '../settings/Login'
import { Busy } from '../ui/Title'
import { CopyButton } from '../ui/CopyButton'
import { MethodPicker } from './MethodPicker'

export function InvitationSheet({
  room,
  settings,
  close,
}: {
  room: Room
  settings: boolean
  close: () => void
}) {
  const { busy, provider, pick, opening, waiting, needsCode, needsLogin, error, report, submit } =
    useInvitation(room, close)
  const login = needsCode && needsLogin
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
      {room.Code && (
        <div className="mInviteReady">
          <span>{inviteStatus(room) || '当前邀请码'}</span>
          <div>
            <CopyButton label="复制邀请码" value={room.Code} sensitive />
            <button
              onClick={async () => {
                try {
                  await shareInvite(room.Code)
                } catch (e) {
                  if (!(e instanceof DOMException && e.name === 'AbortError'))
                    report('无法打开分享面板，请复制邀请码')
                }
              }}
            >
              <Share2 />
              分享
            </button>
          </div>
        </div>
      )}
      <div className="mFormRow">
        <span>邀请方式</span>
        <MethodPicker value={provider} pick={pick} disabled={busy || opening} />
      </div>
      {login && <Login />}
      {room.Code && (
        <button className="mStopInvite" disabled={busy} onClick={() => ask(true)}>
          关闭邀请通道
        </button>
      )}
      <StatusLine message={error || room.InviteError} />
      <footer>
        <button
          disabled={busy || login || opening}
          className="primary"
          onClick={() => (needsCode ? submit('invite') : close())}
        >
          {waiting || opening ? (
            <>
              <Busy />
              正在申请入口…
            </>
          ) : !room.Code ? (
            '生成邀请码'
          ) : !needsCode ? (
            '完成'
          ) : provider === room.Provider ? (
            '重新生成邀请码'
          ) : (
            '切换邀请方式'
          )}
        </button>
      </footer>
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
