import { useLayoutEffect, useRef } from 'react'
import { registerBack } from './channel'

export function useAndroidBack(enabled: boolean, run: () => void, priority = 1) {
  const ref = useRef(run)
  useLayoutEffect(() => {
    ref.current = run
  })
  useLayoutEffect(() => {
    return enabled ? registerBack(priority, () => ref.current()) : undefined
  }, [enabled, priority])
}
