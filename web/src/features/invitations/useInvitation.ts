import { useState } from 'react'
import { useControls } from '@/core/dashboard/controls'
import type { InviteProvider, Room } from '@/core/model/room'
import { requiresLogin } from './providers'

export function useInvitation(room: Room, close: () => void) {
  const { actions, state, busy } = useControls()
  const provider: InviteProvider = 'devtunnel'
  const [error, report] = useState('')
  const [waiting, wait] = useState(false)
  const opening = room.PublicSignal === 'opening'
  const needsCode = !room.Code || room.PublicSignal === 'unverified'
  const needsLogin = requiresLogin(provider, state.Login.Connected)
  async function submit(operation: 'invite' | 'close') {
    if (busy || waiting || (operation === 'invite' && (opening || needsLogin))) return
    wait(true)
    report('')
    try {
      const ok =
        operation === 'close' ? await actions.closeInvite(report) : await actions.invite(provider, report)
      if (ok) close()
    } finally {
      wait(false)
    }
  }
  return {
    provider,
    error,
    report,
    waiting,
    busy: busy || waiting,
    opening,
    needsCode,
    needsLogin,
    submit,
  }
}
