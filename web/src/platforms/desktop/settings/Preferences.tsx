import { useState } from 'react'
import { useControls } from '@/core/dashboard/controls'
import { Avatar } from '@/features/profile/Avatar'
import { Flower } from '@/shared/ui/Mascot'
import { Toggle } from '@/shared/ui/Toggle'
import { AccessPicker } from './AccessPicker'
import { UpdatePanel } from '@/features/update/UpdatePanel'

export function Preferences() {
  const { state, busy, actions, editProfile } = useControls()
  const { Profile: profile } = state
  const [saved, mark] = useState(false)
  async function save(result: Promise<boolean>) {
    mark(false)
    mark(await result)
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
        <Toggle
          label="开机自启"
          on={state.AutoStart}
          toggle={() => void save(actions.setAutoStart(!state.AutoStart))}
        />
        <small>登录 Windows 后在托盘运行，自动回到上次未离开的房间。</small>
        <Toggle
          label="启动时打开浏览器"
          on={state.AutoOpen}
          toggle={() => void save(actions.setAutoOpen(!state.AutoOpen))}
        />
        <small>仅手动启动时打开，开机自启保持静默。</small>
        <AccessPicker />
      </fieldset>
      {state.Room && <small>接入设置在下次连接时生效</small>}
      <UpdatePanel />
    </section>
  )
}
