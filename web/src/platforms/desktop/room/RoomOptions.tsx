import { ChannelDetails } from '@/features/invitations/ChannelDetails'
import type { Room } from '@/core/model/room'
import { useInvitation } from '@/features/invitations/useInvitation'
import { Dialog } from '@/shared/ui/Dialog'

export function RoomOptions({ room, close }: { room: Room; close: () => void }) {
  const { error, busy, disabled, label, confirm, stop } = useInvitation(room, close)
  return (
    <Dialog title="网络设置" close={close}>
      <form
        onSubmit={(e) => {
          e.preventDefault()
          confirm()
        }}
      >
        <fieldset disabled={busy}>
          {room.Code && (
            <label className="row">
              <span>邀请码</span>
              <input aria-label="当前邀请码" value={room.Code} readOnly onFocus={(e) => e.target.select()} />
            </label>
          )}
          <ChannelDetails room={room} />
          {error && (
            <p className="warning" role="alert">
              {error}
            </p>
          )}
        </fieldset>
        <footer>
          {room.Code && (
            <button type="button" disabled={busy} onClick={() => void stop()}>
              暂停本机值守
            </button>
          )}
          <button type="button" onClick={close}>
            取消
          </button>
          <button className="primary" disabled={disabled}>
            {busy ? '应用中…' : label}
          </button>
        </footer>
      </form>
    </Dialog>
  )
}
