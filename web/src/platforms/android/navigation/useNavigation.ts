import { useEffect, useRef, useState } from 'react'
import type { Room } from '@/core/model/room'
import { useAndroidBack } from '../native/useAndroidBack'
import type { Page } from './BottomNavigation'

export function useNavigation(room: Room | null, clearError: () => void) {
  const [page, navigate] = useState<Page>('home')
  const stage = useRef<HTMLDivElement>(null)
  const [peerID, inspect] = useState('')
  const [target, select] = useState('')
  const peer = room?.Peers.find((p) => p.ID === peerID)
  const messages = room?.Messages ?? []
  const [seen, read] = useState(() => messages.at(-1)?.ID ?? 0)
  const unread = messages.filter((m) => !m.Mine && m.ID > seen).length
  useEffect(() => {
    if (peerID && !peer) inspect('')
  }, [peerID, peer])

  function jump(next: Page) {
    if (document.activeElement instanceof HTMLElement) document.activeElement.blur()
    if (next === page && !peer) {
      const section = stage.current?.querySelector<HTMLElement>('section:not([hidden])')
      const scroller = section?.querySelector<HTMLElement>('[role="log"]') || section
      if (scroller) scroller.scrollTop = next === 'messages' ? scroller.scrollHeight : 0
    }
    clearError()
    inspect('')
    navigate(next)
  }
  useAndroidBack(!!peer || page !== 'home', () => jump('home'))

  return { stage, page, jump, inspect, peer, target, select, unread, read }
}
