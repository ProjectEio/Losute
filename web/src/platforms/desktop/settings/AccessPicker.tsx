import { Network, ArrowRightLeft } from 'lucide-react'
import { useControls } from '@/core/dashboard/controls'

export function AccessPicker() {
  const { state, actions } = useControls()
  function select(system: boolean) {
    if (system !== state.Wintun) void actions.setSystemAccess(system)
  }
  return (
    <div className="access">
      <div role="group" aria-label="接入模式">
        <button type="button" aria-pressed={state.Wintun} onClick={() => select(true)}>
          <Network />
          虚拟网卡
        </button>
        <button type="button" aria-pressed={!state.Wintun} onClick={() => select(false)}>
          <ArrowRightLeft />
          反向代理
        </button>
      </div>
    </div>
  )
}
