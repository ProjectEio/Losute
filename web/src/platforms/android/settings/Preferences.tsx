import { useState } from 'react'
import { ChevronRight, Power } from 'lucide-react'
import { useControls } from '@/core/dashboard/controls'
import { Avatar } from '@/features/profile/Avatar'
import { Flower } from '@/shared/ui/Mascot'
import { Confirm } from '@/shared/ui/Dialog'
import { Title } from '../ui/Title'
import { Login } from './Login'
import { ModePicker } from './ModePicker'
import { saveUpdate } from '../native/channel'
import { UpdatePanel } from '@/features/update/UpdatePanel'

export function Preferences() {
  const { state, editProfile, busy, quit } = useControls()
  const [confirm, ask] = useState(false)
  return (
    <section className="mScroll mPreferences">
      <Title title="设置" />
      <button className="mProfileLink mPanel" onClick={editProfile} aria-label="编辑个人资料">
        <span className="mPortrait">
          <Avatar name={state.Profile.Name} />
          <Flower />
        </span>
        <span>
          <b>{state.Profile.Name}</b>
          <small>编辑个人资料</small>
        </span>
        <ChevronRight />
      </button>
      <div className="mSectionTitle">
        <h2>接入模式</h2>
        {!!state.Room && <small>下次连接时生效</small>}
      </div>
      <div className="mPanel">
        <ModePicker expanded />
      </div>
      <div className="mSectionTitle">
        <h2>邀请服务</h2>
      </div>
      <div className="mPanel">
        <Login settings />
      </div>
      <UpdatePanel saveUpdate={saveUpdate} />
      <button className="mExit" onClick={() => ask(true)} disabled={busy}>
        <Power />
        退出 Losute
      </button>
      {confirm && (
        <Confirm
          title={state.Room ? '断开网络并退出？' : '退出 Losute？'}
          label="退出应用"
          close={() => ask(false)}
          accept={quit}
        />
      )}
    </section>
  )
}
