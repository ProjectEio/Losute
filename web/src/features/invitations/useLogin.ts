import { useState } from 'react'
import { useControls } from '@/core/dashboard/controls'
import { shortTime } from '@/shared/time'

export const deviceLoginUrl = 'https://github.com/login/device'

export function useLogin() {
  const {
    state: { Login: login },
    actions,
    busy,
  } = useControls()
  const [waiting, wait] = useState(false)
  const [error, report] = useState('')
  const active = login.Connected || !!login.UserCode
  async function authenticate() {
    if (busy || waiting) return
    wait(true)
    report('')
    try {
      await (active ? actions.logout : actions.login)(report)
    } finally {
      wait(false)
    }
  }
  return {
    login,
    waiting,
    error: error || login.Error,
    busy: busy || waiting,
    authenticate,
    expiry: login.UserCode ? shortTime(login.ExpiresAt) : '',
  }
}
