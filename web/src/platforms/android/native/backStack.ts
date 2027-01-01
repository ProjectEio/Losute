type Handler = { priority: number; run: () => void }

// A sheet outranks a search field, which outranks the page. When two sheets
// are open, the one registered last owns Back.
export function createBackStack(onChange: (enabled: boolean) => void) {
  const handlers = new Set<Handler>()
  return {
    get enabled() {
      return handlers.size > 0
    },
    register(priority: number, run: () => void) {
      const entry = { priority, run }
      handlers.add(entry)
      if (handlers.size === 1) onChange(true)
      return () => {
        if (handlers.delete(entry) && !handlers.size) onChange(false)
      }
    },
    back() {
      let top: Handler | undefined
      for (const entry of handlers) if (!top || entry.priority >= top.priority) top = entry
      top?.run()
    },
  }
}
