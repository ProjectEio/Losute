import { ArrowRight, KeyRound, Sparkles } from 'lucide-react'
import { useControls } from '@/core/dashboard/controls'
import { Avatar } from '@/features/profile/Avatar'
import { MeshHero } from '@/features/lobby/MeshHero'
import { RecentBanner, RecoveryHint, ServerPicker } from '@/features/lobby/LobbyControls'
import { useLobby } from '@/features/lobby/useLobby'
import { StatusLine } from '@/shared/ui/StatusLine'
import { AccessPicker } from '../settings/AccessPicker'

export function Lobby() {
  const { state } = useControls()
  const lobby = useLobby()
  const { joining, join, name, code, fill, busy, submit, submitting, error, report, inviteField } = lobby
  const blocked = busy || state.Recovering
  return (
    <div className="entry">
      <MeshHero name={name || state.Profile.Name} joining={joining} tunnel={state.Wintun} android={false} />
      <Startup lobby={lobby} />
      <div className="lobby">
        <div className="lobbyTabs">
          <button disabled={blocked} onClick={() => join(false)} aria-pressed={!joining}>
            创建网络
          </button>
          <button disabled={blocked} onClick={() => join(true)} aria-pressed={joining}>
            加入网络
          </button>
        </div>
        <form onSubmit={submit}>
          <fieldset disabled={blocked}>
            <ServerPicker lobby={lobby} className="row" />

            <NicknameField lobby={lobby} />
            {joining ? (
              <label className="row">
                <span>邀请码</span>
                <KeyRound />
                <input
                  required
                  type="text"
                  ref={inviteField}
                  inputMode="text"
                  autoCapitalize="none"
                  autoCorrect="off"
                  spellCheck={false}
                  autoComplete="off"
                  value={code}
                  onChange={(e) => fill(e.target.value)}
                  placeholder="粘贴邀请码"
                />
              </label>
            ) : null}
            <AccessPicker />
            <RecoveryHint joining={joining} code={code} />
          </fieldset>
          <StatusLine message={error} clear={() => report('')} />
          <footer>
            <button className="primary" disabled={blocked}>
              <Sparkles />
              {submitting ? '连接中…' : joining ? '加入' : '创建'}
              <ArrowRight />
            </button>
          </footer>
        </form>
      </div>
    </div>
  )
}

function Startup({ lobby }: { lobby: ReturnType<typeof useLobby> }) {
  const { state, actions, busy } = useControls()
  return (
    <>
      {state.Recovering ? (
        <div className="recentBanner">
          <div className="resumeMessage" role="status">
            <b>正在返回 {state.Recent?.Subnet}</b>
            <small>{state.RecoveryError ? state.RecoveryError + '，稍后重试' : '正在连接上次的房间'}</small>
          </div>
          <button type="button" disabled={busy} onClick={() => void actions.leave()}>
            取消恢复
          </button>
        </div>
      ) : (
        <RecentBanner lobby={lobby} />
      )}
      {state.RecoveryError && !state.Recovering && <StatusLine message={state.RecoveryError} />}
    </>
  )
}

function NicknameField({ lobby }: { lobby: ReturnType<typeof useLobby> }) {
  const { editProfile } = useControls()
  const { name, nicknameField, rename } = lobby
  return (
    <div className="row">
      <label htmlFor="nickname">昵称</label>
      <button
        type="button"
        className="portraitLink"
        title="编辑个人资料"
        aria-label="编辑个人资料"
        onClick={editProfile}
      >
        <Avatar name={name} />
      </button>
      <input
        id="nickname"
        ref={nicknameField}
        autoComplete="nickname"
        value={name}
        onChange={(e) => rename(e.target.value)}
        aria-label="昵称"
        placeholder="输入昵称"
        required
        maxLength={24}
      />
    </div>
  )
}
