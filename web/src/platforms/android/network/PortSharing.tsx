import { useState } from 'react'
import { ChevronDown, Network, Plus, X } from 'lucide-react'
import { useControls } from '@/core/dashboard/controls'
import type { Peer } from '@/core/model/network'
import type { PortProtocol, Room } from '@/core/model/room'
import { CopyButton } from '../ui/CopyButton'
import { useAndroidBack } from '../native/useAndroidBack'

const protocols: Record<PortProtocol, string> = { both: 'TCP + UDP', tcp: 'TCP', udp: 'UDP' }

function port(value: string) {
  const n = Number(value)
  return Number.isInteger(n) && n > 0 && n <= 65535 && String(n) === value ? n : 0
}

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

function PortForm({
  peer,
  done,
  report,
}: {
  peer: Peer
  done: () => void
  report: (message: string) => void
}) {
  const { actions, busy } = useControls()
  const [target, setTarget] = useState('')
  const [local, setLocal] = useState('')
  const [protocol, select] = useState<PortProtocol>('both')
  const targetPort = port(target)
  const listenPort = port(local || target)
  async function enable() {
    if (busy || !targetPort || !listenPort) return
    report('')
    const ok = await actions.openPort(
      { PeerID: peer.ID, ListenPort: listenPort, TargetPort: targetPort, Protocol: protocol },
      report,
    )
    if (ok) done()
  }

  return (
    <form
      onSubmit={(event) => {
        event.preventDefault()
        void enable()
      }}
    >
      <div className="mPortInputs">
        <label className="mFormRow">
          <span>成员端口</span>
          <input
            inputMode="numeric"
            required
            maxLength={5}
            value={target}
            onChange={(e) => setTarget(e.target.value)}
            placeholder="1–65535"
          />
        </label>
        <label className="mFormRow">
          <span>手机端口</span>
          <input
            inputMode="numeric"
            maxLength={5}
            value={local}
            onChange={(e) => setLocal(e.target.value)}
            placeholder={target || '同成员端口'}
          />
        </label>
      </div>
      <div className="mPortProtocols" role="group" aria-label="转发协议">
        {(['both', 'tcp', 'udp'] as const).map((p) => (
          <button key={p} type="button" aria-pressed={protocol === p} onClick={() => select(p)}>
            {protocols[p]}
          </button>
        ))}
      </div>
      <p>手机将监听 0.0.0.0。同一局域网内的设备都能访问该成员端口，请只在可信网络开启。</p>
      {(target && !targetPort) || (local && !listenPort) ? <p role="alert">端口需为 1–65535 的整数</p> : null}
      <button type="submit" className="primary" disabled={busy || !targetPort || !listenPort}>
        开启映射
      </button>
    </form>
  )
}
