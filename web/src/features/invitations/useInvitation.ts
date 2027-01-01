import { useState } from 'react'
import { useControls } from '@/core/dashboard/controls'
import type { Room } from '@/core/model/room'
import { invitationAction, invitationLabels } from './invitation'
import { defaultProvider, requiresLogin } from './providers'

export function useInvitation(room: Room, close: () => void) {
  const { actions, state, busy: dashboardBusy } = useControls()
  const [error, report] = useState('')
  const [pending, setPending] = useState<'issue' | 'close' | null>(null)
  const action = invitationAction(room)
  const needsCode = action === 'create' || action === 'replace'
  const needsLogin = needsCode && requiresLogin(defaultProvider, state.Login.Connected)
  const busy = dashboardBusy || pending !== null
  const opening = pending === 'issue' || action === 'opening'
  const disabled = busy || opening || needsLogin

  async function submit(operation: 'issue' | 'close') {
    if (busy) return
    setPending(operation)
    report('')
    try {
      const ok =
        operation === 'close'
          ? await actions.closeInvite(report)
          : await actions.invite(defaultProvider, report)
      if (ok) close()
    } finally {
      setPending(null)
    }
  }

  function confirm() {
    if (disabled) return
    if (action === 'done') close()
    else void submit('issue')
  }

  return {
    error,
    report,
    busy,
    opening,
    needsLogin,
    disabled,
    label: invitationLabels[opening ? 'opening' : action],
    confirm,
    stop: () => submit('close'),
  }
}
