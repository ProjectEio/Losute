import { useEffect, useRef } from 'react'
import { ArrowRight, RotateCcw, Sparkles, X } from 'lucide-react'
import { useControls } from '@/core/dashboard/controls'
import { MeshHero } from '@/features/lobby/MeshHero'
import { useLobby } from '@/features/lobby/useLobby'
import { StatusLine } from '@/shared/ui/StatusLine'
import { Busy } from '../ui/Title'
import { ModePicker } from '../settings/ModePicker'
import { InviteField } from './InviteField'
import { LobbyHeader } from './LobbyHeader'

export function Lobby() {
  const { state } = useControls()
  const lobby = useLobby()
  const { busy, joining, join, code, fill, submit, submitting, report, inviteField } = lobby
  return (
    <div className="mLobby">
      <LobbyHeader />
      <MeshHero name={state.Profile.Name} joining={joining} tunnel={state.Wintun} android />

      <RecentBanner lobby={lobby} />

      <div className="mJoinTabs" role="group" aria-label="组网方式">
        {['创建网络', '加入网络'].map((title, i) => (
          <button
            type="button"
            key={title}
            disabled={busy}
            aria-pressed={joining === !!i}
            onClick={() => join(!!i)}
          >
            {title}
          </button>
        ))}
      </div>

      <form className="mLobbyForm" noValidate onSubmit={submit}>
        <fieldset disabled={busy}>
          {!joining && lobby.servers.length > 1 && (
            <label className="mFormRow">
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

          {joining && <InviteField code={code} input={inviteField} change={fill} report={report} />}
          <div className="mFormRow">
            <span>接入模式</span>
            <ModePicker />
          </div>
          {joining && code.trim().startsWith('L2.') && <small>若房间无人在线，将用原令牌恢复房间。</small>}
        </fieldset>
        <EntryError lobby={lobby} />
        <button className="primary mConnect" disabled={busy}>
          {submitting ? <Busy /> : <Sparkles />}
          {submitting ? '连接中…' : joining ? '加入网络' : '创建网络'}
          <ArrowRight />
        </button>
      </form>
    </div>
  )
}

function EntryError({ lobby }: { lobby: ReturnType<typeof useLobby> }) {
  const { state } = useControls()
  const { error, report } = lobby
  const failed = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (error) failed.current?.scrollIntoView({ block: 'nearest' })
  }, [error])
  return (
    <>
      {(error || state.RecoveryError) && (
        <div ref={failed}>
          <StatusLine message={error || state.RecoveryError} clear={error ? () => report('') : undefined} />
        </div>
      )}
    </>
  )
}

function RecentBanner({ lobby }: { lobby: ReturnType<typeof useLobby> }) {
  const { summary, recovering, quickReconnect, forgetRecent, busy } = lobby
  if (!summary) return null
  return (
    <div className="mRecent">
      <button
        type="button"
        className="mRecentMain"
        aria-label="重连"
        disabled={busy}
        onClick={quickReconnect}
      >
        <span className="mRecentPill">{recovering ? <Busy /> : summary.title}</span>
        <span className="mRecentInfo">
          <b>{summary.detail}</b>
        </span>
        <span className="mRecentTag">
          <RotateCcw />
          重连
        </span>
      </button>
      <button
        type="button"
        className="icon mDismissRecent"
        aria-label="清除上次会话"
        disabled={busy}
        onClick={forgetRecent}
      >
        <X />
      </button>
    </div>
  )
}
