import type { Dashboard } from '../model/dashboard'
import type { Requests } from './requests'

export class SessionExpired extends Error {}

export function createClient(key: string) {
  const headers = { 'X-Losute': key }

  async function request(path: string, options: RequestInit) {
    const response = await fetch('/api/' + path, options)
    if (response.status === 403) throw new SessionExpired('会话已失效，请重新打开 Losute')
    if (!response.ok) throw Error((await response.text()).trim() || '请求失败')
    return response
  }

  async function snapshot(signal: AbortSignal): Promise<Dashboard> {
    const response = await request('state', { headers, signal })
    return response.json()
  }

  async function avatar(id: string, signal: AbortSignal) {
    const response = await request('avatar/' + encodeURIComponent(id), { headers, signal })
    return response.status === 200 ? response.blob() : undefined
  }

  async function post<K extends keyof Requests>(route: K, data: Requests[K]) {
    await request(route, {
      method: 'POST',
      headers: { ...headers, 'Content-Type': 'application/json' },
      body: JSON.stringify(data),
    })
  }
  return { snapshot, avatar, post }
}

export type Client = ReturnType<typeof createClient>
