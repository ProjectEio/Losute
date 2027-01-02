import type { Room } from '@/core/model/room'

export function ChannelDetails({ room }: { room: Room }) {
  if (!room.Code.startsWith('L2.')) return null
  const [, server, number] = room.Code.split('.')
  return (
    <small>
      {server} · 房间 {number} · {room.ServingInvite ? '本机正在值守' : '其他成员正在值守'}
      <br />
      在线成员轮流接入新成员。暂停本机值守不会撤销令牌。
    </small>
  )
}
