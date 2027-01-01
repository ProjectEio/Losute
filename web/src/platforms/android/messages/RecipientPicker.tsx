import { useState } from 'react'
import { ChevronDown, Radio, UserRound } from 'lucide-react'
import type { Peer } from '@/core/model/network'
import { matching } from '@/features/members/peers'
import { Dialog } from '@/shared/ui/Dialog'
import { MemberRow, MemberSearch } from '../members/Members'

type Props = { peers: Peer[]; id: string; select: (id: string) => void; target?: Peer }
export function RecipientPicker({ peers, id, select, target }: Props) {
  const [choose, show] = useState(false)
  const [query, search] = useState('')
  const recipients = matching(peers, query)
  function pick(value: string) {
    select(value)
    show(false)
    search('')
  }

  return (
    <>
      <button className="mTarget" onClick={() => show(true)} aria-haspopup="dialog">
        {id ? <UserRound /> : <Radio />}
        <span>{target ? target.Name : id ? '目标已离开，请重新选择' : '全员广播'}</span>
        {target && <code>{target.IP}</code>}
        <ChevronDown />
      </button>

      {choose && (
        <Dialog title="发送目标" close={() => pick(id)}>
          {peers.length > 5 && <MemberSearch query={query} update={search} />}
          <button className="mBroadcast" aria-pressed={!id} onClick={() => pick('')}>
            <Radio />
            全员广播
            <span className="mRadio" />
          </button>
          {recipients.map((p) => (
            <MemberRow key={p.ID} peer={p} checked={id === p.ID} choose={() => pick(p.ID)} />
          ))}
          {!recipients.length && !!query && <p className="mPlaceholder">没有匹配的成员</p>}
        </Dialog>
      )}
    </>
  )
}
