import { useState } from 'react'
import { ChevronDown, Network, Plus, X } from 'lucide-react'
import { useControls } from '@/core/dashboard/controls'
import type { Peer } from '@/core/model/network'
import type { Room } from '@/core/model/room'
import { CopyButton } from '../ui/CopyButton'
import { useAndroidBack } from '../native/useAndroidBack'

import { PortForm } from './PortForm'
import { protocols } from './ports'

export function PortSharing({ room, peer }: { room: Room; peer: Peer }) {
  const { actions, busy } = useControls()
  const [editing, edit] = useState(false)
  const [error, report] = useState('')
  const shares = room.Shares?.filter((share) => share.PeerID === peer.ID) ?? []
  function toggle() {
    edit(!editing)
    report('')
  }
  useAndroidBack(editing, toggle, 4)
  return (
    <section className="mPanel mPortSharing" aria-label="局域网映射">
      <button className="mPortToggle" onClick={toggle} aria-expanded={editing}>
        <Network />
        <b>局域网映射</b>
        {editing ? <ChevronDown /> : <Plus />}
      </button>
      {shares.map((share) => (
        <div key={share.ListenPort} className="mSharedPort">
          <div>
            <strong>
              {protocols[share.Protocol]} · {share.ListenPort} → {share.TargetPort}
            </strong>
            <button
              className="bare"
              disabled={busy}
              onClick={() => {
                report('')
                void actions.closePort(share, report)
              }}
              aria-label={'关闭映射 ' + share.ListenPort}
            >
              <X />
              关闭
            </button>
          </div>
          {room.LocalIPs?.length ? (
            room.LocalIPs.map((ip) => {
              const value = ip + ':' + share.ListenPort
              return (
                <CopyButton key={ip} label={'复制电脑连接地址 ' + value} value={value}>
                  <code>{value}</code>
                </CopyButton>
              )
            })
          ) : (
            <p role="status">已监听，暂未检测到局域网。请连接 Wi-Fi 或开启手机热点。</p>
          )}
        </div>
      ))}
      {shares.length > 0 && !!room.LocalIPs?.length && (
        <p>电脑连接上方手机地址，流量将转发到 {peer.IP}。离开网络后自动关闭。</p>
      )}
      {editing && <PortForm peer={peer} done={() => edit(false)} report={report} />}
      {error && (
        <p role="alert" className="warning">
          {error}
        </p>
      )}
    </section>
  )
}
