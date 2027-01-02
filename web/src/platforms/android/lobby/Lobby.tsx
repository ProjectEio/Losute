import { useEffect, useRef } from 'react'
import { ArrowRight, Sparkles } from 'lucide-react'
import { useControls } from '@/core/dashboard/controls'
import { MeshHero } from '@/features/lobby/MeshHero'
import { RecentBanner, RecoveryHint, ServerPicker } from '@/features/lobby/LobbyControls'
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

      <RecentBanner lobby={lobby} variant="android" recoveringContent={<Busy />} />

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
          <ServerPicker lobby={lobby} className="mFormRow" />

          {joining && <InviteField code={code} input={inviteField} change={fill} report={report} />}
          <div className="mFormRow">
            <span>接入模式</span>
            <ModePicker />
          </div>
          <RecoveryHint joining={joining} code={code} />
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
