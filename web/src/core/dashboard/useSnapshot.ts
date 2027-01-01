import { useCallback, useEffect, useRef, useState } from 'react'
import { SessionExpired, type Client } from '../api/client'
import type { Dashboard } from '../model/dashboard'

const pollInterval = 1000

// The newest request wins. Background refreshes never overlap a slow poll,
// but an explicit refresh may supersede a snapshot taken before a mutation.
export function useSnapshot(client: Client, active: boolean, expire: () => void) {
  const [state, setState] = useState<Dashboard>()
  const [offline, setOffline] = useState(false)
  const pending = useRef<AbortController | null>(null)

  const refresh = useCallback(async () => {
    if (!active) return
    pending.current?.abort()
    const controller = new AbortController()
    pending.current = controller
    try {
      const next = await client.snapshot(controller.signal)
      if (!controller.signal.aborted) {
        setState(next)
        setOffline(false)
      }
    } catch (e) {
      if (controller.signal.aborted) return
      if (e instanceof SessionExpired) expire()
      else setOffline(true)
    } finally {
      if (pending.current === controller) pending.current = null
    }
  }, [active, client, expire])

  useEffect(() => {
    if (!active) return
    function visible() {
      if (!document.hidden) void refresh()
    }
    queueMicrotask(() => {
      void refresh()
    })
    const timer = window.setInterval(() => {
      if (!pending.current) visible()
    }, pollInterval)
    document.addEventListener('visibilitychange', visible)
    return () => {
      pending.current?.abort()
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', visible)
    }
  }, [active, refresh])
  const patch = useCallback((update: (prev: Dashboard) => Dashboard) => {
    pending.current?.abort()
    setState((prev) => (prev ? update(prev) : prev))
  }, [])

  return { state: active ? state : undefined, offline, refresh, patch }
}
