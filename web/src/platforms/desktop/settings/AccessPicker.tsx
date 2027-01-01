import { Network, ArrowRightLeft } from 'lucide-react'
import { useControls } from '@/core/dashboard/controls'

export function AccessPicker() {
  const { state, actions } = useControls()
  return (
    <div className="access">
      <div role="group" aria-label="接入模式">
        <button
          type="button"
          aria-pressed={state.Wintun}
          onClick={() => !state.Wintun && actions.setSystemAccess(true)}
        >
          <Network />
          虚拟网卡
        </button>
        <button
          type="button"
          aria-pressed={!state.Wintun}
          onClick={() => state.Wintun && actions.setSystemAccess(false)}
        >
          <ArrowRightLeft />
          反向代理
        </button>
      </div>
    </div>
  )
}
