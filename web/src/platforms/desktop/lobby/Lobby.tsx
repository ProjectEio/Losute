import { ArrowRight, KeyRound, RotateCcw, Sparkles, X } from 'lucide-react'
import { useControls } from '@/core/dashboard/controls'
import { Avatar } from '@/features/profile/Avatar'
import { MeshHero } from '@/features/lobby/MeshHero'
import { useLobby } from '@/features/lobby/useLobby'
import { StatusLine } from '@/shared/ui/StatusLine'
import { AccessPicker } from '../settings/AccessPicker'

export function Lobby() {
  const { state } = useControls()
  const lobby = useLobby()
  const { joining, join, name, code, fill, busy, submit, submitting, error, report, inviteField } = lobby
  return (
    <div className="entry">
      <MeshHero name={name || state.Profile.Name} joining={joining} tunnel={state.Wintun} android={false} />
      <RecentBanner lobby={lobby} />
      <div className="lobby">
        <div className="lobbyTabs">
          <button disabled={busy} onClick={() => join(false)} aria-pressed={!joining}>
            创建网络
          </button>
          <button disabled={busy} onClick={() => join(true)} aria-pressed={joining}>
            加入网络
          </button>
        </div>
        <form onSubmit={submit}>
          <fieldset disabled={busy}>
            {!joining && lobby.servers.length > 1 && (
              <label className="row">
                信令服务器
                <select value={lobby.server} onChange={(e) => lobby.choose(e.target.value)}>
                  {lobby.servers.map((id) => (
                    <option key={id} value={id}>
                      {id}
                    </option>
                  ))}
                </select>
              </label>
            )}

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
            {joining && code.trim().startsWith('L2.') && (
              <button type="button" disabled={busy} onClick={lobby.reopen}>
                用此令牌重建房间
              </button>
            )}
          </fieldset>
          <StatusLine message={error} clear={() => report('')} />
          <footer>
            <button className="primary" disabled={busy}>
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

function RecentBanner({ lobby }: { lobby: ReturnType<typeof useLobby> }) {
  const { summary, recovering, quickReconnect, forgetRecent, busy } = lobby
  if (!summary) return null
  return (
    <div className="recentBanner">
      <button type="button" className="recentMain" aria-label="重连" disabled={busy} onClick={quickReconnect}>
        <span className="recentPill">{recovering ? '恢复中' : summary.title}</span>
        <span className="recentDetail">{summary.detail}</span>
        <span className="recentTag">
          <RotateCcw />
          重连
        </span>
      </button>
      <button
        type="button"
        className="icon recentDismiss"
        title="清除上次会话"
        aria-label="清除上次会话"
        disabled={busy}
        onClick={forgetRecent}
      >
        <X />
      </button>
    </div>
  )
}
