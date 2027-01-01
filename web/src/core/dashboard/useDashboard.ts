import { useCallback, useRef, useState } from 'react'
import { SessionExpired, type Client } from '../api/client'
import type { Dashboard } from '../model/dashboard'
import type { Submit } from './actions'
import { useCommandQueue } from './useCommandQueue'
import { useSnapshot } from './useSnapshot'

type Phase = 'active' | 'locked' | 'exited'
export const offlineMessage = '本地服务离线，正在重连'

export function useDashboard(client: Client) {
  const [phase, setPhase] = useState<Phase>('active')
  const [error, report] = useState('')
  // React may not have rendered a terminal phase yet when a second step
  // (such as joining after saving a nickname) resumes in the same tick.
  const closed = useRef(false)
  const finish = useCallback((next: 'locked' | 'exited') => {
    closed.current = true
    setPhase(next)
  }, [])
  const expire = useCallback(() => finish('locked'), [finish])
  const { state: snapshot, offline, refresh } = useSnapshot(client, phase === 'active', expire)
  const clearError = useCallback(() => report(''), [])

  const post = useCallback<Submit>(
    async (path, body, onError = report) => {
      if (closed.current) return false
      try {
        await client.post(path, body)
        return true
      } catch (e) {
        if (e instanceof SessionExpired) expire()
        else onError(e instanceof Error ? e.message : '请求失败')
        return false
      }
    },
    [client, expire],
  )

  const sync = useCallback(async () => {
    if (!closed.current) await refresh()
    return !closed.current
  }, [refresh])
  const { actions, busy, pending } = useCommandQueue(post, sync, clearError)
  const state = snapshot && pending.reduce<Dashboard>((view, change) => ({ ...view, ...change }), snapshot)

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
      update: client.update,
      refresh,
      quit,
      clearError,
      busy: busy || offline,
      warning: offline ? offlineMessage : error || state?.SettingsWarning || '',
      dismissWarning: error && !offline ? clearError : undefined,
    },
  }
}
