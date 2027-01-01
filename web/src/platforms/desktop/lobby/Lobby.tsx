import { ArrowRight, Globe2, KeyRound, RotateCcw, Sparkles, X } from 'lucide-react'
import { useControls } from '@/core/dashboard/controls'
import { Avatar } from '@/features/profile/Avatar'
import { MeshHero } from '@/features/lobby/MeshHero'
import { useLobby } from '@/features/lobby/useLobby'
import { providerOptions } from '@/features/invitations/providers'
import { StatusLine } from '@/shared/ui/StatusLine'
import { Select } from '../ui/Select'
import { DevLogin } from '../settings/DevLogin'
import { AccessPicker } from '../settings/AccessPicker'

export function Lobby() {
  const { state, editProfile } = useControls()
  const {
    joining,
    join,
    name,
    rename,
    code,
    fill,
    provider,
    pick,
    summary,
    recovering,
    quickReconnect,
    forgetRecent,
    busy,
    login,
    submit,
    submitting,
    error,
    report,
    nicknameField,
    inviteField,
  } = useLobby()
  return (
    <div className="entry">
      <MeshHero name={name || state.Profile.Name} joining={joining} tunnel={state.Wintun} android={false} />
      {summary && (
        <div className="recentBanner">
          <button
            type="button"
            className="recentMain"
            aria-label="重连"
            disabled={busy}
            onClick={() => void quickReconnect()}
          >
            <span className="recentPill">{recovering ? '恢复中' : summary.title}</span>
            <span className="recentDetail">{summary.detail || '上次会话'}</span>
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
      )}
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
            {joining ? (
              <label className="row">
                <span>邀请码</span>
                <KeyRound />
                <input
                  required
                  type="url"
                  ref={inviteField}
                  inputMode="url"
                  autoCapitalize="none"
                  autoCorrect="off"
                  spellCheck={false}
                  autoComplete="off"
                  value={code}
                  onChange={(e) => fill(e.target.value)}
                  placeholder="粘贴邀请码"
                />
              </label>
            ) : (
              <>
                <div className="row">
                  <label>邀请方式</label>
                  <Select
                    label="邀请方式"
                    value={provider}
                    options={providerOptions}
                    onChange={pick}
                    disabled={busy}
                    leading={<Globe2 />}
                  />
                </div>
                {login && <DevLogin />}
              </>
            )}
            <AccessPicker />
          </fieldset>
          <StatusLine message={error} clear={() => report('')} />
          <footer>
            <button className="primary" disabled={busy || login}>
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
