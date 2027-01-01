import { useCallback, useRef, useState } from 'react'
import { SessionExpired, type Client } from '../api/client'
import type { Requests } from '../api/requests'
import { useActions, type Submit } from './actions'
import { useSnapshot } from './useSnapshot'

type Phase = 'active' | 'locked' | 'exited'
export const offlineMessage = '本地服务离线，正在重连'

export function useDashboard(client: Client) {
  const [phase, setPhase] = useState<Phase>('active')
  const [error, report] = useState('')
  const [busy, setBusy] = useState(false)
  const inFlight = useRef(false)
  const pendingToggle = useRef<Promise<unknown>>(Promise.resolve())
  // React may not have rendered a terminal phase yet when a second step
  // (such as joining after saving a nickname) resumes in the same tick.
  const closed = useRef(false)
  const finish = useCallback((next: 'locked' | 'exited') => {
    closed.current = true
    setPhase(next)
  }, [])
  const expire = useCallback(() => finish('locked'), [finish])
  const { state, offline, refresh, patch } = useSnapshot(client, phase === 'active', expire)
  const clearError = useCallback(() => report(''), [])

  const submit = useCallback<Submit>(
    async (path, body, onError = report) => {
      if (closed.current) return false
      const toggle = path === 'settings' && ('Wintun' in body || 'AutoOpen' in body)
      async function send() {
        if (closed.current) return false
        try {
          await client.post(path, body)
          if (!closed.current) await refresh()
          return !closed.current
        } catch (e) {
          if (e instanceof SessionExpired) expire()
          else {
            onError(e instanceof Error ? e.message : '请求失败')
            // Undo an optimistic change using the server's current preferences.
            if (toggle && !closed.current) await refresh()
          }
          return false
        }
      }

      // Preference changes queue in click order without locking the whole dashboard.
      if (toggle) {
        const update = body as Extract<Requests['settings'], { Wintun: boolean } | { AutoOpen: boolean }>
        patch((prev) => ({ ...prev, ...update }))
        const run = pendingToggle.current.then(send)
        pendingToggle.current = run.catch(() => {})
        return run
      }
      if (inFlight.current) return false
      inFlight.current = true
      report('')
      setBusy(true)
      try {
        await pendingToggle.current
        return await send()
      } finally {
        inFlight.current = false
        setBusy(false)
      }
    },
    [client, expire, patch, refresh],
  )
  const actions = useActions(submit)

  async function quit() {
    if (closed.current) return
    try {
      await client.post('quit', {})
      finish('exited')
    } catch (e) {
      if (e instanceof SessionExpired) expire()
      else report(state?.Android ? '退出失败，请稍后重试' : '退出失败，请使用托盘菜单')
    }
  }
  return {
    phase,
    offline,
    state,
    controls: {
      actions,
      avatar: client.avatar,
      refresh,
      quit,
      clearError,
      busy: busy || offline,
      warning: offline ? offlineMessage : error || state?.SettingsWarning || '',
      dismissWarning: error && !offline ? clearError : undefined,
    },
  }
}
