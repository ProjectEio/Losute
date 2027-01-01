import { createBackStack } from './backStack'

let channel: MessagePort | undefined
let sequence = 0
const waiting = new Map<number, (result?: string) => void>()
const stack = createBackStack((enabled) => channel?.postMessage(enabled ? 'listen' : 'root'))
export const registerBack = stack.register

function onKeyboard(open: boolean) {
  document.documentElement.dataset.ime = open ? 'open' : 'closed'
  if (open)
    requestAnimationFrame(() => {
      const field = document.activeElement
      if (field instanceof HTMLInputElement) field.scrollIntoView({ block: 'nearest' })
    })
}

const edges = ['top', 'right', 'bottom', 'left']

function onInsets(raw: string) {
  const parts = raw.split(',').map(Number)
  if (parts.length !== edges.length || parts.some((v) => !Number.isFinite(v) || v < 0)) return
  const style = document.documentElement.style
  edges.forEach((edge, i) => style.setProperty('--inset-' + edge, parts[i] + 'px'))
}

function receive({ data }: MessageEvent<unknown>) {
  if (typeof data !== 'string') return
  if (data === 'back') return stack.back()
  if (data === 'ime-open' || data === 'ime-closed') return onKeyboard(data === 'ime-open')
  if (data.startsWith('insets:')) return onInsets(data.slice(7))
  if (data.startsWith('{')) receiveReply(data)
}

function receiveReply(data: string) {
  try {
    const { id, value } = JSON.parse(data)
    if (Number.isInteger(id)) waiting.get(id)?.(typeof value === 'string' ? value : undefined)
  } catch {
    // A malformed native reply is not a successful clipboard operation.
  }
}

// MainActivity sends a one-shot port on page load. Register before the
// dashboard fetch and lazy shell import so the first IME message survives.
function attach(event: MessageEvent) {
  const port = event.ports[0]
  if (event.data !== 'losute-android' || event.source || event.ports.length !== 1 || !port) return
  disconnect()
  channel = port
  channel.onmessage = receive
  channel.postMessage(stack.enabled ? 'listen' : 'root')
}

function disconnect() {
  channel?.close()
  channel = undefined
  for (const finish of waiting.values()) finish()
}

export function listenForAndroid() {
  window.addEventListener('message', attach)
  return () => {
    window.removeEventListener('message', attach)
    disconnect()
  }
}

function nativeRequest(action: 'paste' | 'copy' | 'share' | 'saveUpdate', text: string, sensitive: boolean) {
  const port = channel
  if (!port) return Promise.reject(Error('系统操作不可用'))
  const id = ++sequence
  return new Promise<string>((resolve, reject) => {
    const timeout = window.setTimeout(() => waiting.get(id)?.(), 2000)
    waiting.set(id, (value) => {
      waiting.delete(id)
      window.clearTimeout(timeout)
      if (value === undefined) reject(Error('系统操作不可用'))
      else resolve(value)
    })
    try {
      port.postMessage(JSON.stringify({ action, text, sensitive, id }))
    } catch {
      waiting.get(id)?.()
    }
  })
}

export const pasteInvite = () => nativeRequest('paste', '', false)
export const saveUpdate = () => nativeRequest('saveUpdate', '', false)
export const copyText = (text: string, sensitive = false) => nativeRequest('copy', text, sensitive)
export const shareInvite = (text: string) => nativeRequest('share', text, true)
