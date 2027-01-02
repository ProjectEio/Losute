import { useCallback, useMemo, useState } from 'react'
import type { PreferenceChange } from '../api/requests'
import { createActions, type Submit } from './actions'
import { createCommandQueue } from './commandQueue'

export function useCommandQueue(post: Submit, sync: () => Promise<boolean>, clearError: () => void) {
  const [queue] = useState(createCommandQueue)
  const [busy, setBusy] = useState(false)
  const [pending, setPending] = useState<PreferenceChange[]>([])

  const submit = useCallback<Submit>(
    async (path, body, onError) => {
      const result = queue.foreground(async () => {
        if (!(await post(path, body, onError))) return false
        return sync()
      })
      if (!result) return false
      setBusy(true)
      clearError()
      try {
        return await result
      } finally {
        setBusy(false)
      }
    },
    [clearError, queue, post, sync],
  )

  const setPreference = useCallback(
    (change: PreferenceChange) => {
      setPending((items) => [...items, change])
      return queue.enqueue(async () => {
        try {
          const saved = await post('settings', change)
          // Refresh even on failure so rollback uses the server's current value.
          const active = await sync()
          return saved && active
        } finally {
          // Later clicks must remain visible across the current refresh.
          setPending((items) => items.slice(1))
        }
      })
    },
    [queue, post, sync],
  )

  const actions = useMemo(() => createActions(submit, setPreference), [submit, setPreference])
  return { actions, busy, pending }
}
