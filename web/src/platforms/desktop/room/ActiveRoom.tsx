import { useState } from 'react'
import { Check, Copy, LogOut, Pencil, RefreshCw, SlidersHorizontal } from 'lucide-react'
import type { Room } from '@/core/model/room'
import { useControls } from '@/core/dashboard/controls'
import { Avatar } from '@/features/profile/Avatar'
import { useCopy } from '@/shared/hooks/useCopy'
import { Confirm } from '@/shared/ui/Dialog'
import { RoomOptions } from './RoomOptions'
import { RoomMonitor } from './RoomMonitor'

export function ActiveRoom({ room }: { room: Room }) {
  const { actions, busy } = useControls()
  const [dialog, show] = useState<'config' | 'invite' | 'leave' | null>(null)

  const { copied, copy } = useCopy(
    (text) => navigator.clipboard.writeText(text),
    () => show('config'),
  )
  const opening = room.PublicSignal === 'opening'
  const leave = '离开网络'
  return (
    <>
      <div className="roomBar">
        <RoomIdentity room={room} />
        <div className="inline">
          <button
            className="primary"
            onClick={() => (room.Code ? void copy(room.Code) : show('invite'))}
            disabled={busy || opening}
          >
            {copied ? <Check /> : <Copy />}
            {inviteLabel(room, copied)}
          </button>
          <button
            className="icon"
            title="刷新连接"
            aria-label="刷新连接"
            disabled={busy}
            onClick={() => void actions.reconnect()}
          >
            <RefreshCw />
          </button>
          <button className="icon" title="网络设置" aria-label="网络设置" onClick={() => show('config')}>
            <SlidersHorizontal />
          </button>
          <button
            className="icon leave"
            title={leave}
            aria-label={leave}
            disabled={busy}
            onClick={() => show('leave')}
          >
            <LogOut />
          </button>
        </div>
      </div>
      {room.InviteError && (
        <div className="warning" role="alert">
          邀请入口创建失败：{room.InviteError}
        </div>
      )}
      {room.Warning && <div className="warning">{room.Warning}</div>}
      {room.Access === 'mapping' && room.LAN.Adapter && (
        <p className="serviceMode">
          <span>反向代理</span> <code>127.0.0.1</code> → <code>{room.LAN.IP}</code>
        </p>
      )}
      <RoomMonitor room={room} />
      {(dialog === 'config' || dialog === 'invite') && (
        <RoomOptions generating={dialog === 'invite'} room={room} close={() => show(null)} />
      )}
      {dialog === 'leave' && <Confirm title={leave + '？'} close={() => show(null)} accept={actions.leave} />}
    </>
  )
}

function inviteLabel(room: Room, copied: boolean) {
  if (room.PublicSignal === 'opening') return '正在申请入口…'
  if (!room.Code) return '邀请成员'
  return copied ? '已复制' : '复制邀请码'
}

function RoomIdentity({ room }: { room: Room }) {
  const { editProfile } = useControls()
  return (
    <div className="identity">
      <button
        type="button"
        className="editProfile"
        aria-label="编辑个人资料"
        title="编辑个人资料"
        onClick={editProfile}
      >
        <Avatar name={room.Name} />
        <b>{room.Name}</b>
        <Pencil />
      </button>
      <code>{room.LAN.IP}</code>
      {room.PublicSignal === 'checking' && !room.Peers.length && (
        <span role="status" className="checking">
          正在验证邀请入口…
        </span>
      )}
      {room.PublicSignal === 'unverified' && !room.Peers.length && (
        <span role="status" className="unverified">
          邀请入口不可用
        </span>
      )}
    </div>
  )
}
