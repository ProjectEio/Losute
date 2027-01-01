import { useState, type FormEvent } from 'react'
import { useControls } from '@/core/dashboard/controls'
import type { Room } from '@/core/model/room'
import { reachable } from '../members/peers'

// The parent owns recipient selection. A draft belongs to a stable member ID,
// never to a mutable nickname or IP. The empty ID explicitly means broadcast.
export function useComposer(room: Room, id: string, afterSend?: () => void) {
  const { actions, busy } = useControls()
  const [drafts, write] = useState<Record<string, string>>({})
  const [sending, setSending] = useState(false)
  const text = drafts[id] ?? ''
  const peers = room.Peers
  const target = peers.find((p) => p.ID === id)
  const missing = !!id && !target
  const online = target ? reachable(target) || target.OnDemand : !id && peers.some(reachable)
  const available = online && !sending && !busy
  const canSend = available && !!text.trim()

  function setText(value: string) {
    write((current) => ({ ...current, [id]: value }))
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!canSend) return
    setSending(true)
    try {
      if (await actions.send(text, id)) {
        // Keep edits made while the request was in flight.
        write((current) => (current[id] === text ? { ...current, [id]: '' } : current))
        afterSend?.()
      }
    } finally {
      setSending(false)
    }
  }
  return { target, missing, available, canSend, sending, submit, text, setText }
}
