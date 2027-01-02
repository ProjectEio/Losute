import type { Room } from '@/core/model/room'

// A snapshot can change while the sheet is open. Derive the action from
// the current code and public entry state on both platforms.
export function invitationAction({ PublicSignal, Code }: Pick<Room, 'PublicSignal' | 'Code'>) {
  if (PublicSignal === 'opening') return 'opening'
  if (PublicSignal === 'retrying') return 'retry'
  if (!Code) return 'create'
  if (PublicSignal && PublicSignal !== 'ready' && PublicSignal !== 'checking') return 'replace'
  return 'done'
}

export const invitationLabels = {
  opening: '正在申请入口…',
  create: '参与值守',
  retry: '立即重试',
  replace: '重新生成邀请码',
  done: '完成',
} satisfies Record<ReturnType<typeof invitationAction>, string>

export function showInviteStatus(room: Room) {
  const state = room.PublicSignal
  return state !== '' && state !== 'ready' && state !== 'opening' && state !== 'retrying'
}

const entryStatus = {
  '': '',
  opening: '正在申请邀请入口…',
  retrying: '正在恢复邀请入口…',
  checking: '正在验证邀请入口…',
  dns: '邀请入口域名解析失败',
  timeout: '邀请入口响应超时',
  unreachable: '无法连接邀请入口',
  protocol: '邀请入口未返回匹配的 Losute 版本',
  invalid: '邀请入口地址无效',
  ready: '邀请入口已就绪',
} satisfies Record<Exclude<Room['PublicSignal'], 'http-error'>, string>

export function inviteStatus({ PublicSignal, SignalHTTP }: Room) {
  return PublicSignal === 'http-error' ? `邀请入口返回 HTTP ${SignalHTTP}` : entryStatus[PublicSignal]
}
