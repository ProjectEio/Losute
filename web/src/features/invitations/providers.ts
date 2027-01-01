import type { AuthProvider } from '@/core/model/dashboard'
import type { InviteProvider, Room } from '@/core/model/room'

export const providers = {
  devtunnel: { value: 'devtunnel', label: 'Dev Tunnels', short: 'Dev Tunnels' },
} as const

export const providerOptions = Object.values(providers)

export const authProviders = {
  microsoft: {
    value: 'microsoft',
    label: '微软账号',
    short: '微软登录',
    url: 'https://login.microsoft.com/device',
    verifyText: '在微软页面输入验证码',
  },
  github: {
    value: 'github',
    label: 'GitHub',
    short: 'GitHub 登录',
    url: 'https://github.com/login/device',
    verifyText: '在 GitHub 输入验证码',
  },
} as const

export const authProviderOptions = Object.values(authProviders)

export function authProviderInfo(provider?: AuthProvider | '') {
  return provider === 'microsoft' || provider === 'github' ? authProviders[provider] : null
}

export function requiresLogin(provider: InviteProvider, connected: boolean) {
  return provider === 'devtunnel' && !connected
}

export function invitationLabel(room: Room, regenerate: boolean) {
  if (!room.Code) return '生成邀请码'
  return regenerate ? '重新生成邀请码' : '完成'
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
