import { useCallback, useRef, useState } from 'react'
import type { PreferenceChange } from '../api/requests'
import { useActions, type Submit } from './actions'

// Only one foreground command can own the form. Preferences stay interactive
// and share the same queue so joining observes the chosen access mode.
export function useCommandQueue(post: Submit, sync: () => Promise<boolean>, clearError: () => void) {
  const tail = useRef(Promise.resolve(true))
  const inFlight = useRef(false)
  const [busy, setBusy] = useState(false)
  const [pending, setPending] = useState<PreferenceChange[]>([])

  const enqueue = useCallback((run: () => Promise<boolean>) => {
    const result = tail.current.then(run)
    tail.current = result.catch(() => false)
    return result
  }, [])

  const submit = useCallback<Submit>(
    async (path, body, onError) => {
      if (inFlight.current) return false
      inFlight.current = true
      setBusy(true)
      clearError()
      try {
        return await enqueue(async () => {
          if (!(await post(path, body, onError))) return false
          return sync()
        })
      } finally {
        inFlight.current = false
        setBusy(false)
      }
    },
    [clearError, enqueue, post, sync],
  )

  const setPreference = useCallback(
    (change: PreferenceChange) => {
      setPending((queue) => [...queue, change])
      return enqueue(async () => {
        try {
          const saved = await post('settings', change)
          // Refresh even on failure so rollback uses the server's current value.
          const active = await sync()
          return saved && active
        } finally {
          // Later clicks must remain visible across the current refresh.
          setPending((queue) => queue.slice(1))
        }
      })
    },
    [enqueue, post, sync],
  )

  const actions = useActions(submit, setPreference)
  return { actions, busy, pending }
}
