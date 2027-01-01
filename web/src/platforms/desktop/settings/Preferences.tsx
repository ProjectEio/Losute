import { useState } from 'react'
import { useControls } from '@/core/dashboard/controls'
import { Avatar } from '@/features/profile/Avatar'
import { Flower } from '@/shared/ui/Mascot'
import { Toggle } from '@/shared/ui/Toggle'
import { AccessPicker } from './AccessPicker'
import { DevLogin } from './DevLogin'
import { UpdatePanel } from '@/features/update/UpdatePanel'

export function Preferences() {
  const { state, busy, actions, editProfile } = useControls()
  const { Profile: profile } = state
  const [saved, mark] = useState(false)
  async function flip() {
    mark(false)
    mark(await actions.setAutoOpen(!state.AutoOpen))
  }
  return (
    <section className="editor narrow">
      <div className="titleLine">
        <h1>
          <Flower />
          设置
        </h1>
        <small role="status">{saved ? '已保存' : ''}</small>
      </div>
      <fieldset disabled={busy}>
        <button type="button" className="editProfile" aria-label="编辑个人资料" onClick={editProfile}>
          <Avatar name={profile.Name} />
          <b>{profile.Name || '我'}</b>
          <span>编辑资料</span>
        </button>
        <Toggle label="启动时打开浏览器" on={state.AutoOpen} toggle={() => void flip()} />
        <AccessPicker />
        <DevLogin />
      </fieldset>
      {state.Room && <small>接入设置在下次连接时生效</small>}
      <UpdatePanel />
    </section>
  )
}
