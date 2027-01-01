import { useEffect, useRef, useState } from 'react'

// Timers belong to the button, not to the lifetime of the app. A second
// copy should restart the feedback period rather than run two timers.
export function useCopy(write: (value: string) => Promise<unknown>, fallback?: () => void) {
  const [copied, mark] = useState(false)
  const timer = useRef<number | undefined>(undefined)
  const mounted = useRef(true)
  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
      window.clearTimeout(timer.current)
    }
  }, [])
  async function copy(value: string) {
    try {
      await write(value)
      if (!mounted.current) return
      window.clearTimeout(timer.current)
      mark(true)
      timer.current = window.setTimeout(() => mark(false), 1600)
    } catch {
      if (mounted.current) fallback?.()
    }
  }
  return { copied, copy }
}
