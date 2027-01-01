import type { AuthProvider } from '@/core/model/dashboard'
import type { InviteProvider } from '@/core/model/room'

export const providers = {
  devtunnel: { value: 'devtunnel', label: 'Dev Tunnels', short: 'Dev Tunnels' },
} as const

export const defaultProvider = providers.devtunnel.value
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
