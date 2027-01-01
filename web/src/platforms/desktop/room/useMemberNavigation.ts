import { useLayoutEffect, useRef, type KeyboardEvent } from 'react'
import type { Peer } from '@/core/model/network'

export function useMemberNavigation(
  peers: Peer[],
  selected: string | undefined,
  filter: string,
  select: (id: string) => void,
) {
  const list = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const el = list.current
    const row = el?.querySelector<HTMLElement>('[aria-pressed="true"]')
    if (!el || !row) return
    function reveal(container: HTMLElement, item: HTMLElement) {
      const bounds = container.getBoundingClientRect()
      const rect = item.getBoundingClientRect()
      if (rect.left < bounds.left || rect.right > bounds.right)
        container.scrollLeft += rect.left - bounds.left - (bounds.width - rect.width) / 2
      if (rect.top < bounds.top) container.scrollTop += rect.top - bounds.top
      else if (rect.bottom > bounds.bottom) container.scrollTop += rect.bottom - bounds.bottom
    }
    reveal(el, row)
    const observer = new ResizeObserver(() => reveal(el, row))
    observer.observe(el)
    return () => observer.disconnect()
  }, [selected, filter, peers.length])

  function navigate(event: KeyboardEvent<HTMLButtonElement>, index: number) {
    let next = index
    switch (event.key) {
      case 'ArrowUp':
      case 'ArrowLeft':
        next--
        break
      case 'ArrowDown':
      case 'ArrowRight':
        next++
        break
      case 'Home':
        next = 0
        break
      case 'End':
        next = peers.length - 1
        break
      default:
        return
    }
    event.preventDefault()
    const member = peers[next]
    if (!member) return
    select(member.ID)
    list.current?.querySelectorAll('button')[next]?.focus({ preventScroll: true })
  }

  return { list, navigate }
}
