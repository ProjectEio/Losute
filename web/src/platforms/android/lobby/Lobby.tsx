import { useEffect, useRef } from 'react'
import { ArrowRight, Cloud, Github, RotateCcw, Sparkles, X } from 'lucide-react'
import { useControls } from '@/core/dashboard/controls'
import { providerOptions } from '@/features/invitations/providers'
import { MeshHero } from '@/features/lobby/MeshHero'
import { useLobby } from '@/features/lobby/useLobby'
import { StatusLine } from '@/shared/ui/StatusLine'
import { Busy } from '../ui/Title'
import { ModePicker } from '../settings/ModePicker'
import { Login } from '../settings/Login'
import { InviteField } from './InviteField'
import { LobbyHeader } from './LobbyHeader'

const providerIcons = { cloudflared: Cloud, devtunnel: Github }

export function Lobby() {
  const { state } = useControls()
  const {
    busy,
    joining,
    join,
    provider,
    pick,
    code,
    fill,
    login,
    summary,
    recovering,
    quickReconnect,
    forgetRecent,
    submit,
    submitting,
    error,
    report,
    inviteField,
  } = useLobby()
  const failed = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (error) failed.current?.scrollIntoView({ block: 'nearest' })
  }, [error])
  return (
    <div className="mLobby">
      <LobbyHeader />
      <MeshHero name={state.Profile.Name} joining={joining} tunnel={state.Wintun} android />

      {summary && (
        <div className="mRecent">
          <button
            type="button"
            className="mRecentMain"
            aria-label="重连"
            disabled={busy}
            onClick={() => void quickReconnect()}
          >
            <span className="mRecentPill">{recovering ? <Busy /> : summary.title}</span>
            <span className="mRecentInfo">
              <b>{summary.detail || '上次会话'}</b>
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
      )}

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
          {joining ? (
            <InviteField code={code} input={inviteField} change={fill} report={report} />
          ) : (
            <div className="mFormRow">
              <span>邀请方式</span>
              <div className="mProviderChips" role="group" aria-label="邀请方式">
                {providerOptions.map(({ value, short }) => {
                  const Icon = providerIcons[value]
                  return (
                    <button
                      type="button"
                      key={value}
                      aria-pressed={provider === value}
                      onClick={() => pick(value)}
                    >
                      <Icon />
                      {short}
                    </button>
                  )
                })}
              </div>
            </div>
          )}
          <div className="mFormRow">
            <span>接入模式</span>
            <ModePicker />
          </div>
        </fieldset>
        {error && (
          <div ref={failed}>
            <StatusLine message={error} clear={() => report('')} />
          </div>
        )}
        <button className="primary mConnect" disabled={busy || login}>
          {submitting ? <Busy /> : <Sparkles />}
          {submitting ? '连接中…' : joining ? '加入网络' : '创建网络'}
          <ArrowRight />
        </button>
      </form>
      {login && <Login />}
    </div>
  )
}
