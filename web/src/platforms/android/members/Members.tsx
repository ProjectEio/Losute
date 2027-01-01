import { ChevronRight, Search, X } from 'lucide-react'
import type { Peer } from '@/core/model/network'
import { Avatar } from '@/features/profile/Avatar'
import { connectionLabel, reachable, rtt } from '@/features/members/peers'
import { rttText } from '@/features/diagnostics/format'

export function MemberSearch({ query, update }: { query: string; update: (s: string) => void }) {
  return (
    <div className="mSearch">
      <Search />
      <input
        type="search"
        aria-label="查找成员"
        placeholder="搜索昵称、IP 或 MAC"
        enterKeyHint="search"
        value={query}
        onChange={(e) => update(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Enter' && !e.nativeEvent.isComposing) e.currentTarget.blur()
        }}
      />
      {query && (
        <button className="icon" aria-label="清空搜索" onClick={() => update('')}>
          <X />
        </button>
      )}
    </div>
  )
}

export function MemberRow({ peer, choose, checked }: { peer: Peer; choose: () => void; checked?: boolean }) {
  const online = reachable(peer)
  return (
    <button type="button" className="mMember" onClick={choose} aria-pressed={checked}>
      <span className="mPortrait">
        <Avatar peer={peer} />
        <i className={online ? (peer.ViaID ? 'via' : 'up') : ''} />
      </span>
      <span className="mPeerName">
        <b>{peer.Name}</b>
        <code>{peer.IP || '—'}</code>
      </span>
      <span className="mLinkStats">
        {online && <b className={peer.ViaID ? 'via' : 'good'}>{rttText(rtt(peer))}</b>}
        <small>{connectionLabel(peer)}</small>
      </span>
      {checked === undefined ? <ChevronRight /> : <span className="mRadio" />}
    </button>
  )
}
