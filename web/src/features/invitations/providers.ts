import type { InviteProvider, Room } from '@/core/model/room'

export const providers = {
  devtunnel: { value: 'devtunnel', label: 'GitHub / Dev Tunnels', short: 'Dev Tunnels' },
  cloudflared: { value: 'cloudflared', label: 'Cloudflare', short: 'Cloudflare' },
} as const

export const providerOptions = Object.values(providers)

export function requiresLogin(provider: InviteProvider, connected: boolean) {
  return provider === 'devtunnel' && !connected
}

export function inviteStatus(room: Room) {
  switch (room.PublicSignal) {
    case 'opening':
      return '正在申请邀请入口…'
    case 'checking':
      return '正在验证邀请入口…'
    case 'unverified':
      return '邀请入口尚未连通'
    case 'ready':
      return '邀请入口已就绪'
    default:
      return ''
  }
}
