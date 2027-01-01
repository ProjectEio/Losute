import { useLayoutEffect, useRef } from 'react'
import type { Message } from '@/core/model/room'

export function useMessageHistory(messages: Message[], visible: boolean, read: (id: number) => void) {
  const history = useRef<HTMLDivElement>(null)
  const bottom = useRef(true)

  const latest = messages.at(-1)?.ID ?? 0
  function follow() {
    const node = history.current
    if (node) node.scrollTop = node.scrollHeight
    bottom.current = true
  }
  // Reading older messages, including across tab changes, should neither
  // clear the unread count nor move the scroll position on an incoming message.
  useLayoutEffect(() => {
    if (visible && bottom.current) {
      follow()
      read(latest)
    }
  }, [visible, latest, messages.length, read])
  useLayoutEffect(() => {
    const el = history.current
    if (!visible || !el) return
    const resize = new ResizeObserver(() => {
      if (bottom.current) follow()
    })
    resize.observe(el)
    return () => resize.disconnect()
  }, [visible])

  function onScroll() {
    const el = history.current
    if (!visible || !el) return
    bottom.current = el.scrollHeight - el.scrollTop - el.clientHeight < 44
    if (bottom.current) read(latest)
  }
  function goToBottom() {
    follow()
    read(latest)
  }
  return { history, onScroll, follow, goToBottom }
}
