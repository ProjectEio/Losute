import { registerBack } from './channel'

export function mountSheet(dialog: HTMLDialogElement, title: HTMLDivElement) {
  const dismiss = () => dialog.dispatchEvent(new Event('cancel', { cancelable: true }))
  const remove = registerBack(20, dismiss)
  const listeners = new AbortController()
  const { signal } = listeners
  let start = 0
  title.addEventListener(
    'pointerdown',
    (event) => {
      if (!event.isPrimary || event.button || (event.target as Element).closest('button')) return
      title.setPointerCapture(event.pointerId)
      start = event.clientY
      dialog.classList.add('dragging')
    },
    { signal },
  )
  title.addEventListener(
    'pointermove',
    (event) => {
      if (title.hasPointerCapture(event.pointerId))
        dialog.style.translate = '0 ' + Math.max(0, event.clientY - start) + 'px'
    },
    { signal },
  )
  title.addEventListener(
    'pointerup',
    (event) => {
      if (!title.hasPointerCapture(event.pointerId)) return
      if (event.clientY - start > Math.min(dialog.offsetHeight * 0.3, 100)) dismiss()
    },
    { signal },
  )
  title.addEventListener(
    'lostpointercapture',
    () => {
      dialog.classList.remove('dragging')
      dialog.style.removeProperty('translate')
    },
    { signal },
  )
  return () => {
    listeners.abort()
    remove()
  }
}
