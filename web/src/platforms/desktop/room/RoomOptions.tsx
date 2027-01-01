import type { Room } from '@/core/model/room'
import { useInvitation } from '@/features/invitations/useInvitation'
import { providerOptions } from '@/features/invitations/providers'
import { Dialog } from '@/shared/ui/Dialog'
import { DevLogin } from '../settings/DevLogin'
import { Select } from '../ui/Select'

export function RoomOptions({
  room: r,
  generating,
  close,
}: {
  room: Room
  generating: boolean
  close: () => void
}) {
  const { provider, pick, error, busy, opening, changed, needsLogin, submit } = useInvitation(r, close)
  const invite = !opening && (generating || changed)
  const needLogin = invite && needsLogin
  return (
    <Dialog title="网络设置" close={close}>
      <form
        onSubmit={async (e) => {
          e.preventDefault()
          if (invite) await submit('invite')
          else close()
        }}
      >
        <fieldset disabled={busy}>
          {r.Code && (
            <label className="row">
              <span>邀请码</span>
              <input aria-label="当前邀请码" value={r.Code} readOnly onFocus={(e) => e.target.select()} />
            </label>
          )}
          <div className="row">
            <label>邀请方式</label>
            <Select
              label="邀请方式"
              value={provider}
              options={providerOptions}
              onChange={pick}
              disabled={opening || busy}
            />
          </div>
          {needLogin && <DevLogin />}
          {error && (
            <p className="warning" role="alert">
              {error}
            </p>
          )}
        </fieldset>
        <footer>
          {r.Code && (
            <button type="button" disabled={busy} onClick={() => submit('close')}>
              关闭邀请通道
            </button>
          )}
          <button type="button" onClick={close}>
            取消
          </button>
          <button className="primary" disabled={busy || needLogin}>
            {busy ? '应用中…' : generating ? '生成邀请码' : '应用'}
          </button>
        </footer>
      </form>
    </Dialog>
  )
}
