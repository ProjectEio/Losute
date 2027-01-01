import type { Room } from '@/core/model/room'

// A snapshot can change while the sheet is open. Derive the action from
// the current code and public entry state on both platforms.
export function invitationAction({ PublicSignal, Code }: Pick<Room, 'PublicSignal' | 'Code'>) {
  if (PublicSignal === 'opening') return 'opening'
  if (!Code) return 'create'
  if (PublicSignal === 'unverified') return 'replace'
  return 'done'
}

export const invitationLabels = {
  opening: '正在申请入口…',
  create: '生成邀请码',
  replace: '重新生成邀请码',
  done: '完成',
} satisfies Record<ReturnType<typeof invitationAction>, string>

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
    case '':
      return ''
  }
}
