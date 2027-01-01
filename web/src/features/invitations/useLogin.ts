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

  async function signIn(provider: AuthProvider) {
    if (busy || waiting) return
    wait(true)
    report('')
    try {
      await actions.login(provider, report)
    } finally {
      wait(false)
    }
  }

  async function signOut() {
    if (busy || waiting) return
    wait(true)
    report('')
    try {
      await actions.logout(report)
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
    signIn,
    signOut,
    expiry: login.UserCode ? shortTime(login.ExpiresAt) : '',
  }
}
