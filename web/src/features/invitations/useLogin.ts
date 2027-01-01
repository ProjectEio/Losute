import { useState } from 'react'
import { useControls } from '@/core/dashboard/controls'
import type { AuthProvider } from '@/core/model/dashboard'
import { shortTime } from '@/shared/time'
import { authProviderInfo } from './providers'

export function useLogin() {
  const {
    state: { Login: login },
    actions,
    busy,
  } = useControls()
  const [waiting, wait] = useState(false)
  const [error, report] = useState('')
  const activeProvider = authProviderInfo(login.Provider)

  async function update(provider?: AuthProvider) {
    if (busy || waiting) return
    wait(true)
    report('')
    try {
      if (provider) await actions.login(provider, report)
      else await actions.logout(report)
    } finally {
      wait(false)
    }
  }

  return {
    login,
    activeProvider,
    waiting,
    error: error || login.Error,
    busy: busy || waiting,
    signIn: (provider: AuthProvider) => update(provider),
    signOut: () => update(),
    expiry: login.UserCode ? shortTime(login.ExpiresAt) : '',
  }
}
