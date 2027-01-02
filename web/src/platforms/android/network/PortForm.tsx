import { useState } from 'react'
import { useControls } from '@/core/dashboard/controls'
import type { Peer } from '@/core/model/network'
import type { PortProtocol } from '@/core/model/room'
import { portMapping, protocols } from './ports'

export function PortForm({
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
  const { share, invalid } = portMapping(peer.ID, target, local, protocol)
  async function enable() {
    if (busy || !share) return
    report('')
    const ok = await actions.openPort(share, report)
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
      {invalid ? <p role="alert">端口需为 1–65535 的整数</p> : null}
      <button type="submit" className="primary" disabled={busy || !share}>
        开启映射
      </button>
    </form>
  )
}
