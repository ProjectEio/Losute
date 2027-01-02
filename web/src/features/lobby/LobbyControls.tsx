import type { ReactNode } from 'react'
import { RotateCcw, X } from 'lucide-react'
import { useLobby } from './useLobby'
import './lobby.css'

type LobbyState = ReturnType<typeof useLobby>

const RECENT_CLASSES = {
  desktop: {
    card: 'recentBanner',
    main: 'recentMain',
    pill: 'recentPill',
    tag: 'recentTag',
    dismiss: 'icon recentDismiss',
  },
  android: {
    card: 'mRecent',
    main: 'mRecentMain',
    pill: 'mRecentPill',
    tag: 'mRecentTag',
    dismiss: 'icon mDismissRecent',
  },
} as const

type RecentBannerProps = {
  lobby: LobbyState
  variant?: keyof typeof RECENT_CLASSES
  recoveringContent?: ReactNode
}

export function RecentBanner({
  lobby,
  variant = 'desktop',
  recoveringContent = '恢复中',
}: RecentBannerProps) {
  const { summary, recovering, quickReconnect, forgetRecent, busy } = lobby
  if (!summary) return null
  const names = RECENT_CLASSES[variant]
  const android = variant === 'android'
  return (
    <div className={names.card}>
      <button type="button" className={names.main} aria-label="重连" disabled={busy} onClick={quickReconnect}>
        <span className={names.pill}>{recovering ? recoveringContent : summary.title}</span>
        {android ? (
          <span className="mRecentInfo">
            <b>{summary.detail}</b>
          </span>
        ) : (
          <span className="recentDetail">{summary.detail}</span>
        )}
        <span className={names.tag}>
          <RotateCcw />
          重连
        </span>
      </button>
      <button
        type="button"
        className={names.dismiss}
        title={android ? undefined : '清除上次会话'}
        aria-label="清除上次会话"
        disabled={busy}
        onClick={forgetRecent}
      >
        <X />
      </button>
    </div>
  )
}

export function ServerPicker({ lobby, className }: { lobby: LobbyState; className: string }) {
  if (lobby.joining || lobby.servers.length <= 1) return null
  return (
    <label className={className}>
      信令服务器
      <select value={lobby.server} onChange={(e) => lobby.choose(e.target.value)}>
        {lobby.servers.map((id) => (
          <option key={id} value={id}>
            {id}
          </option>
        ))}
      </select>
    </label>
  )
}

export function RecoveryHint({ joining, code }: { joining: boolean; code: string }) {
  if (!joining || !code.trim().startsWith('L2.')) return null
  return <small>若房间无人在线，将用原令牌恢复房间。</small>
}
