import { useEffect, useEffectEvent, useRef, useState } from 'react'
import { useControls } from '@/core/dashboard/controls'
import { defaultProvider } from '../invitations/providers'
import { nicknameForSettings } from '../profile/profile'

type Entry =
  | { action: 'host'; nickname: string; server?: string }
  | { action: 'join'; nickname: string; code: string }
  | { action: 'reconnect'; nickname: string }

// Manual entry and automatic recovery share the same save-before-connect
// operation. Windows recovery runs in the tray before the browser opens.
export function useLobbyConnection() {
  const { actions, state, busy: dashboardBusy } = useControls()
  const [error, report] = useState('')
  const [pending, setPending] = useState<Entry['action'] | null>(null)
  const busy = dashboardBusy || pending !== null

  async function connect(entry: Entry) {
    const { nickname, action } = entry
    setPending(action)
    report('')
    try {
      if (nickname !== state.Profile.Name) {
        const saved = await actions.saveProfile(
          { nickname: nicknameForSettings(state.Profile, nickname) },
          report,
        )
        if (!saved) return
      }
      switch (action) {
        case 'reconnect':
          await actions.reconnect(nickname, report)
          break
        case 'join':
          await actions.join(nickname, entry.code, report)
          break
        case 'host':
          await actions.host(nickname, defaultProvider, report, entry.server)
          break
      }
    } finally {
      setPending(null)
    }
  }

  const revision =
    state.Android && !state.RecoveryError && state.Recent?.Active ? state.Recent.UpdatedAt : undefined
  const attempted = useRef<number | undefined>(undefined)
  const resume = useEffectEvent(() => connect({ action: 'reconnect', nickname: state.Profile.Name }))
  // Polling can replace the snapshot many times while a saved session is active.
  useEffect(() => {
    if (busy || revision === undefined || attempted.current === revision) return
    let cancelled = false
    queueMicrotask(() => {
      if (cancelled) return
      attempted.current = revision
      void resume()
    })
    return () => {
      cancelled = true
    }
  }, [busy, revision])

  return {
    error,
    report,
    busy,
    connect,
    submitting: pending === 'join' || pending === 'host',
    recovering: pending === 'reconnect',
  }
}
