import { useState, type ReactNode } from 'react'
import { Power, Settings2, UsersRound } from 'lucide-react'
import { useControls } from '@/core/dashboard/controls'
import { UpdatePanel } from '@/features/update/UpdatePanel'
import { StatusLine } from '@/shared/ui/StatusLine'
import { Confirm } from '@/shared/ui/Dialog'
import { usePage } from './usePage'
import { Lobby } from './lobby/Lobby'
import { ActiveRoom } from './room/ActiveRoom'
import { Preferences } from './settings/Preferences'
import './index.css'

const pages = [
  ['room', '组网', UsersRound],
  ['settings', '设置', Settings2],
] as const

export default function DesktopApp({ children }: { children: ReactNode }) {
  const { state, quit, warning, dismissWarning } = useControls()
  const page = usePage()
  const [confirm, ask] = useState(false)
  return (
    <>
      <header>
        <div className="shell topbar">
          <a className="brand" href="#room">
            <img src="/losute.png" alt="" width="44" />
            <span>Losute</span>
          </a>
          <nav>
            {pages.map(([key, label, Icon]) => (
              <a key={key} href={'#' + key} aria-current={page === key ? 'page' : undefined}>
                <Icon />
                {label}
              </a>
            ))}
          </nav>
          <div className="service">
            <button className="icon" title="退出 Losute" aria-label="退出 Losute" onClick={() => ask(true)}>
              <Power />
            </button>
          </div>
        </div>
      </header>
      <main className="shell">
        {page !== 'settings' && <UpdatePanel notice />}
        <StatusLine message={warning} clear={dismissWarning} />
        {page === 'settings' ? (
          <Preferences />
        ) : state.Room ? (
          <ActiveRoom key={state.Room.ID} room={state.Room} />
        ) : (
          <Lobby />
        )}
      </main>
      {children}
      {confirm && (
        <Confirm
          title={state.Room ? '断开网络并退出 Losute？' : '退出 Losute？'}
          close={() => ask(false)}
          accept={quit}
        />
      )}
    </>
  )
}
