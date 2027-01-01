import { ArrowRightLeft, Check, ShieldCheck } from 'lucide-react'
import { useControls } from '@/core/dashboard/controls'

const modes = [
  { vpn: true, label: '网络隧道', icon: ShieldCheck },
  { vpn: false, label: '反向代理', icon: ArrowRightLeft },
] as const

export function ModePicker({ expanded = false }: { expanded?: boolean }) {
  const { actions, state, busy } = useControls()
  return (
    <div className={'mModes' + (expanded ? ' expanded' : '')}>
      <div role="group" aria-label="接入模式">
        {modes.map(({ vpn, label, icon: Icon }) => {
          const selected = vpn === state.Wintun
          return (
            <button
              type="button"
              key={label}
              disabled={busy}
              aria-pressed={selected}
              onClick={() => {
                if (!selected) void actions.setSystemAccess(vpn)
              }}
            >
              <span className="mSymbol">
                <Icon />
              </span>
              <span>{label}</span>
              {expanded && <span className="mRadio">{selected && <Check />}</span>}
            </button>
          )
        })}
      </div>
    </div>
  )
}
