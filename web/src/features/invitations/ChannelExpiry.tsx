import type { Room } from '@/core/model/room'

export function ChannelExpiry({ room }: { room: Room }) {
  if (!room.Code || !room.InviteExpiresAt) return null
  const [, server, number] = room.Code.split('.')
  const until = new Date(room.InviteExpiresAt).toLocaleTimeString('zh-CN', { hour12: false })
  return (
    <small>
      {server} · 房间 {number} · 邀请有效至 {until}。到期后可用原令牌重开，已连接成员不受影响。
    </small>
  )
}
