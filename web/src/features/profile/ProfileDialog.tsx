import { useRef } from 'react'
import { Camera, RotateCcw } from 'lucide-react'
import { Dialog } from '@/shared/ui/Dialog'
import { Toggle } from '@/shared/ui/Toggle'
import { StatusLine } from '@/shared/ui/StatusLine'
import { Avatar } from './Avatar'
import { useProfileEditor } from './useProfileEditor'

export function ProfileDialog({ close }: { close: () => void }) {
  const picker = useRef<HTMLInputElement>(null)
  const { name, setName, hidden, hide, photo, error, disabled, restore, choosePhoto, submit, useDefault } =
    useProfileEditor(close)
  return (
    <Dialog title="个人资料" close={close}>
      <form onSubmit={(event) => void submit(event)}>
        <fieldset className="profileEditor" disabled={disabled}>
          <input
            hidden
            ref={picker}
            type="file"
            accept="image/jpeg,image/png,image/webp"
            onChange={(event) => void choosePhoto(event)}
          />
          <button
            className="picturePicker"
            type="button"
            onClick={() => picker.current?.click()}
            aria-label="更换头像"
            title="更换头像"
          >
            {!hidden && photo ? (
              <img className="avatar" src={photo} alt="" />
            ) : (
              <Avatar name={name} hidden={hidden} windows={useDefault} />
            )}
            <Camera />
          </button>
          <label className="row">
            <span>昵称</span>
            <input
              required
              maxLength={24}
              aria-label="我的昵称"
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </label>
          <Toggle label="共享头像" on={!hidden} toggle={() => hide(!hidden)} />
          <StatusLine message={error} />
        </fieldset>
        <footer>
          <button className="bare" type="button" disabled={disabled} onClick={restore}>
            <RotateCcw />
            恢复默认
          </button>
          <button className="primary" disabled={disabled}>
            保存
          </button>
        </footer>
      </form>
    </Dialog>
  )
}
